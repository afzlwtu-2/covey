package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/discovery"
	"covey/internal/linkctl"
	"covey/internal/migrate"
	netprocess "covey/internal/netgw/process"
	"covey/internal/netstats"
	"covey/internal/platform"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport/direct"
	"covey/protocol"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func resolveInterfaceCIDR(preferred string) (string, string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", "", err
	}
	pick := func(n net.Interface) (string, bool) {
		if n.Flags&net.FlagUp == 0 || n.Flags&net.FlagLoopback != 0 {
			return "", false
		}
		addrs, err := n.Addrs()
		if err != nil {
			return "", false
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsLinkLocalUnicast() {
					ones, _ := ipNet.Mask.Size()
					return fmt.Sprintf("%s/%d", v4.String(), ones), true
				}
			}
		}
		return "", false
	}
	if preferred != "" && preferred != "auto" {
		for _, n := range ifaces {
			if n.Name == preferred {
				if c, ok := pick(n); ok {
					return n.Name, c, nil
				}
			}
		}
	}
	for _, n := range ifaces {
		low := strings.ToLower(n.Name)
		if strings.HasPrefix(low, "tailscale") || strings.HasPrefix(low, "tun") ||
			strings.HasPrefix(low, "wg") || strings.HasPrefix(low, "docker") ||
			strings.HasPrefix(low, "waydroid") || strings.HasPrefix(low, "veth") ||
			strings.HasPrefix(low, "virbr") || strings.HasPrefix(low, "br-") {
			continue
		}
		if c, ok := pick(n); ok {
			return n.Name, c, nil
		}
	}
	return "", "", fmt.Errorf("no active private IPv4 LAN interface available (preferred=%q)", preferred)
}

func runAgent() error {
	if err := platform.BindNetwork(); err != nil {
		return err
	}
	f := parseAgentFlags()
	state, name, iface, cidr, port, loopbackPort := f.state, f.name, f.iface, f.cidr, f.port, f.loopbackPort
	noDiscovery, systemTailnet := f.noDiscovery, f.systemTailnet
	if *f.showVersion {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"name":    "covey-core",
			"role":    "agent",
			"version": protocol.GoCoreVersion,
			"go":      runtime.Version(),
			"os":      runtime.GOOS,
			"arch":    runtime.GOARCH,
		})
	}
	if *f.termuxFiles && (runtime.GOOS != "android" || os.Geteuid() < 10000) {
		return errors.New("Termux file management requires an unprivileged Android app user")
	}
	if *state == "" {
		return fmt.Errorf("--state required")
	}
	watchAndroid := runtime.GOOS == "android" && *f.followAndroid
	watchLAN := runtime.GOOS != "android" && strings.EqualFold(strings.TrimSpace(*cidr), "auto")
	activeIface := *iface
	activeCIDR := *cidr
	if watchLAN {
		for {
			ri, rc, rerr := resolveInterfaceCIDR(*iface)
			if rerr == nil {
				activeIface, activeCIDR = ri, rc
				break
			}
			time.Sleep(time.Second)
		}
	}
	var androidRoute androidAgentRoute
	loopbackRoute := androidAgentRoute{Interface: "lo", CIDR: "127.0.0.1/8"}
	if watchAndroid {
		next, err := readAndroidAgentRoute(*state)
		if err != nil || next.useNetwork() != nil {
			next = loopbackRoute
			_ = next.useNetwork()
		}
		androidRoute = next
		activeIface, activeCIDR = next.Interface, next.CIDR
	}
	p, err := direct.NewCIDR(activeIface, activeCIDR)
	if err != nil && watchAndroid {
		androidRoute = loopbackRoute
		_ = androidRoute.useNetwork()
		activeIface, activeCIDR = androidRoute.Interface, androidRoute.CIDR
		p, err = direct.NewCIDR(activeIface, activeCIDR)
	}
	if err != nil {
		return err
	}
	s, err := storage.Open(*state)
	if err != nil {
		return err
	}
	defer s.Close()
	if *f.deferMigrations {
		if steps, _, err := migrate.Pending(s); err == nil && len(steps) > 0 {
			b, _ := json.Marshal(map[string]any{"migrations_deferred": len(steps)})
			fmt.Fprintln(os.Stderr, string(b))
		}
	} else {
		runMigrations(context.Background(), s, *state)
	}
	id, err := auth.Load(s, *name)
	if err != nil {
		return err
	}
	// Keep ~/.ssh/config's Covey names current after an update even with no window open, so
	// a new pinning rule (such as the Tailscale route's host key alias) applies at once. It
	// changes only a file the Remote terminal add-on had included there.
	if err := refreshIncludedSSHConfig(s, *state, id); err != nil {
		fmt.Fprintf(os.Stderr, "{\"ssh_config_error\":%q}\n", err.Error())
	}
	if err := defaultExports(s); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if *f.relayName != "" {
		go runEmbeddedRelay(ctx, embeddedRelay{name: *f.relayName, fleets: f.relayFleets, listen: *f.relayListen,
			state: *f.relayState, pushGateway: *f.relayPushGateway, pushClient: *f.relayPushClient})
	}
	defer cancel()
	go watchModuleChanges(ctx, *state, s)
	defer linkctl.CloseWifiDirect()
	go func() {
		if err := netprocess.ServeProcessProxy(ctx, *state); err != nil {
			fmt.Fprintln(os.Stderr, "Covey process proxy:", err)
		}
	}()
	var primaryMu sync.Mutex
	var currentPrimaryP = p
	var primaryCancel context.CancelFunc
	var primaryCtx context.Context
	var primaryLn net.Listener
	var stopPrimaryDisc func()

	var newSrv func() *server.Server
	var dynMu sync.Mutex
	dynCancels := map[string]context.CancelFunc{}
	stopDynamic := func() {
		dynMu.Lock()
		for k, cancelFn := range dynCancels {
			cancelFn()
			delete(dynCancels, k)
		}
		dynMu.Unlock()
	}
	defer stopDynamic()
	var overlays *overlayListeners
	if runtime.GOOS == "linux" && *port > 0 {
		overlays = newOverlayListeners(*port, *systemTailnet)
		defer overlays.close()
	}
	tailnetHint := func() string {
		if overlays != nil {
			endpoint, _ := overlays.endpoints()
			return endpoint
		}
		if runtime.GOOS == "android" {
			return sidecarRoute(ctx, *state, "tailnet")
		}
		return ""
	}

	startPrimaryDiscoveryFor := func(pctx context.Context, dp *direct.Provider, portNum int) (bool, string) {
		if *noDiscovery || dp.Address.IsLoopback() {
			return false, ""
		}
		primaryMu.Lock()
		defer primaryMu.Unlock()
		if stopPrimaryDisc != nil {
			stopPrimaryDisc()
			stopPrimaryDisc = nil
		}
		stop, e := discovery.Advertise(pctx, dp, id.ID, id.Name, portNum, tailnetHint)
		if e != nil {
			return false, e.Error()
		}
		stopPrimaryDisc = stop
		return true, ""
	}
	startPrimaryDiscovery := func() error {
		primaryMu.Lock()
		dp := currentPrimaryP
		lnRef := primaryLn
		primaryMu.Unlock()
		if dp == nil || lnRef == nil {
			return nil
		}
		_, errStr := startPrimaryDiscoveryFor(ctx, dp, lnRef.Addr().(*net.TCPAddr).Port)
		if errStr != "" {
			return fmt.Errorf("%s", errStr)
		}
		return nil
	}

	bindPrimary := func(newIface, newCIDR string) (net.Listener, *direct.Provider, bool, string, error) {
		dp, derr := direct.NewCIDR(newIface, newCIDR)
		if derr != nil {
			return nil, nil, false, "", derr
		}
		pctx, pcancel := context.WithCancel(ctx)
		// The previous listener may hold the same address and port (the Android network
		// changed but kept its IP): close it first so the port stays the same.
		release := func(addr string) bool {
			primaryMu.Lock()
			defer primaryMu.Unlock()
			if primaryLn == nil || primaryLn.Addr().String() != addr {
				return false
			}
			_ = primaryLn.Close()
			primaryLn = nil
			return true
		}
		newLn, lerr := listenLAN(pctx, dp, lanListenPorts(*port, watchAndroid && dp.Address.IsLoopback()), release)
		if lerr != nil {
			pcancel()
			return nil, nil, false, "", lerr
		}
		primaryMu.Lock()
		if stopPrimaryDisc != nil {
			stopPrimaryDisc()
			stopPrimaryDisc = nil
		}
		if primaryLn != nil {
			_ = primaryLn.Close()
		}
		if primaryCancel != nil {
			primaryCancel()
		}
		currentPrimaryP = dp
		primaryCancel = pcancel
		primaryCtx = pctx
		primaryLn = newLn
		activeIface = newIface
		activeCIDR = newCIDR
		primaryMu.Unlock()
		if !dp.Address.IsLoopback() {
			client.SetAnnounce(newLn.Addr().String())
		} else {
			client.SetAnnounce("")
		}
		writeLiveLAN(*state, newIface, newCIDR)
		okDisc, errDisc := startPrimaryDiscoveryFor(pctx, dp, newLn.Addr().(*net.TCPAddr).Port)
		return newLn, dp, okDisc, errDisc, nil
	}

	ln, curP, discoveryOK, discoveryError, err := bindPrimary(activeIface, activeCIDR)
	if err != nil && watchAndroid && !p.Address.IsLoopback() {
		androidRoute = loopbackRoute
		_ = androidRoute.useNetwork()
		ln, curP, discoveryOK, discoveryError, err = bindPrimary(androidRoute.Interface, androidRoute.CIDR)
		if err == nil {
			p = curP
		}
	}
	if err != nil {
		return err
	}
	defer func() {
		primaryMu.Lock()
		if stopPrimaryDisc != nil {
			stopPrimaryDisc()
			stopPrimaryDisc = nil
		}
		if primaryLn != nil {
			_ = primaryLn.Close()
		}
		if primaryCancel != nil {
			primaryCancel()
		}
		primaryMu.Unlock()
	}()
	var appLoopback net.Listener
	if watchAndroid {
		appLoopback, err = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(*loopbackPort)))
		if err != nil {
			return err
		}
		defer appLoopback.Close()
	}
	if !*noDiscovery && !discoveryOK && !curP.Address.IsLoopback() {
		fmt.Fprintln(os.Stderr, "mDNS unavailable:", discoveryError)
	}
	publishListener := func(ln net.Listener, dp *direct.Provider, discoveryOK bool, discoveryError string) {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"id": id.ID, "name": id.Name, "endpoint": ln.Addr().String(), "interface": dp.Interface,
			"transport": dp.ID(), "approved_lan": dp.Prefix.String(), "discovery": discoveryOK,
			"discovery_error": discoveryError, "selection": androidRoute.Selection,
		})
	}
	publishListener(ln, curP, discoveryOK, discoveryError)

	startDynamic := func(dynIface, dynCidr string) {
		key := dynIface + ":" + dynCidr
		dp, derr := direct.NewCIDR(dynIface, dynCidr)
		if derr != nil {
			return
		}
		listenPort := *port
		if listenPort <= 0 {
			listenPort = 8731
		}
		dynMu.Lock()
		if _, exists := dynCancels[key]; exists {
			dynMu.Unlock()
			return
		}
		dctx, dcancel := context.WithCancel(ctx)
		dynCancels[key] = dcancel
		dynMu.Unlock()
		go func() {
			dln, lerr := dp.Listen(dctx, net.JoinHostPort(dp.Address.String(), strconv.Itoa(listenPort)))
			if lerr != nil {
				dcancel()
				dynMu.Lock()
				delete(dynCancels, key)
				dynMu.Unlock()
				return
			}
			defer dln.Close()
			if !*noDiscovery {
				if dstop, aerr := discovery.Advertise(dctx, dp, id.ID, id.Name, dln.Addr().(*net.TCPAddr).Port, tailnetHint); aerr == nil {
					defer dstop()
				}
			}
			_ = newSrv().Serve(dctx, netstats.Listen(agentActivity.track(dln), netstats.TransportLAN))
		}()
	}

	refreshRoutes := func() {
		if overlays == nil {
			return
		}
		primaryMu.Lock()
		primaryAddress := primaryLn.Addr().String()
		primaryMu.Unlock()
		overlays.refresh(ctx, primaryAddress, func(ln net.Listener, source server.TailnetTagSource) {
			go func() { _ = newSrv().ServeWithTailnetTags(ctx, netstats.Listen(agentActivity.track(ln), ""), source) }()
		})
	}
	sharedStats := &server.AgentStats{}
	statusName := "agent-status.json"
	if runtime.GOOS == "android" && os.Getenv("COVEY_DIRECT_AGENT") == "1" {
		statusName = "agent-direct-status.json"
	}
	publisher := agentStatusPublisher{path: filepath.Join(*state, statusName)}
	writeAgentStatus := func(running bool) {
		primaryMu.Lock()
		status := agentStatus{
			Running:   running,
			PID:       os.Getpid(),
			Discovery: stopPrimaryDisc != nil,
		}
		if primaryLn != nil {
			status.Endpoint = primaryLn.Addr().String()
		}
		if currentPrimaryP != nil {
			status.Interface = currentPrimaryP.Interface
			status.CIDR = currentPrimaryP.Prefix.String()
		}
		primaryMu.Unlock()
		policy, policyErr := s.NetworkPolicy(ctx, nil)
		status.AgentSSHEnabled = running && !*f.disableAgentSSH && policyErr == nil && policy["network_agent_ssh"] &&
			(runtime.GOOS != "linux" || os.Geteuid() != 0)
		status.AgentStatsSnapshot = sharedStats.Snapshot()
		_ = publisher.publish(status)
		// The app reads these while it shows traffic; this loop is fast only then.
		_ = netstats.Flush(*state)
	}
	// Records when counting started this boot, so the terminal's share starts from here.
	_, _ = netstats.Read(*state)
	netstats.AutoFlush(*state)
	startTrafficHistory(ctx, *state)
	writeAgentStatus(true)
	stopStatus, statusDone := make(chan struct{}), make(chan struct{})
	defer func() {
		close(stopStatus)
		<-statusDone
		writeAgentStatus(false)
	}()
	go func() {
		defer close(statusDone)
		// Live counters matter only while the app shows them: it touches STATE/wake/ui as it
		// reads the status, which keeps 2 s updates for a while; otherwise once a minute.
		uiWake := watchDir(ctx, agentWakeDir(*state, agentWakeUI))
		var fastUntil time.Time
		timer := time.NewTimer(statusInterval(fastUntil))
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopStatus:
				return
			case _, ok := <-uiWake:
				if !ok {
					uiWake = nil
					continue
				}
				fastUntil = time.Now().Add(statusFastWindow)
				writeAgentStatus(true)
			case <-timer.C:
				writeAgentStatus(true)
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(statusInterval(fastUntil))
		}
	}()
	agentRoute := func() (string, string) {
		primaryMu.Lock()
		defer primaryMu.Unlock()
		if currentPrimaryP == nil {
			return activeIface, activeCIDR
		}
		return currentPrimaryP.Interface, netip.PrefixFrom(currentPrimaryP.Address, currentPrimaryP.Prefix.Bits()).String()
	}
	env := newAgentEnv(ctx, f, s, id, agentRoute)
	defer env.close()
	programs := newProgramHost(ctx, env, os.Args[1:])
	stopServices := env.startServices(programs)
	defer func() {
		cancel()
		stopServices()
	}()
	server.SetOnSessionEnded(func() { agentActivity.extendHold(terminalWakeHold) })
	defer server.SetOnSessionEnded(nil)
	newSrv = func() *server.Server {
		srv := env.server()
		srv.OnActivity = agentActivity.noteActivity
		srv.Programs = programs
		srv.StopSync = func() {
			if err := stopSyncJobs(*state, s); err != nil {
				fmt.Fprintln(os.Stderr, "stop folder sync:", err)
			}
		}
		srv.Stats = sharedStats
		if apk := os.Getenv("COVEY_APP_PACKAGE"); runtime.GOOS == "android" && filepath.IsAbs(apk) {
			srv.UpdatePackage = apk
		}
		// Read from the settings file: a server that runs no Agents service is still a server.
		srv.ServerAgent = func() bool {
			role, _ := agentRole(*state)
			return isServerRole(role)
		}
		srv.Capabilities = func(ctx context.Context) *protocol.DeviceCapabilities {
			caps := linkctl.DetectCapabilities(ctx)
			caps.Battery = platform.Battery(*state)
			if srv.ServerAgent() {
				caps.Kind = protocol.DeviceKindServer
			}
			if overlays != nil {
				refreshRoutes()
				caps.TailnetEndpoint, caps.WireGuardEndpoints = overlays.endpoints()
			}
			primaryMu.Lock()
			if primaryLn != nil {
				if a, ok := primaryLn.Addr().(*net.TCPAddr); ok && !a.IP.IsLoopback() {
					caps.LANEndpoints = []string{a.String()}
				}
			}
			primaryMu.Unlock()
			if runtime.GOOS == "android" {
				caps.TailnetEndpoint = sidecarRoute(ctx, *state, "tailnet")
				if ep := sidecarRoute(ctx, *state, "wireguard"); ep != "" {
					caps.WireGuardEndpoints = []string{ep}
				}
			}
			return caps
		}
		srv.LinkActive = func(ctx context.Context) bool { return linkctl.ActiveDirectLink(ctx, *state)["active"] == true }
		srv.PrepareLink = func(pctx context.Context, req protocol.ConnectionPrepareRequest) (protocol.ConnectionPrepareResult, error) {
			return linkctl.Prepare(pctx, *state, req, startDynamic)
		}
		srv.RestoreLink = func(rctx context.Context) (protocol.ConnectionPrepareResult, error) {
			go func() {
				time.Sleep(150 * time.Millisecond)
				stopDynamic()
				_, _ = linkctl.Restore(ctx, *state)
				_ = startPrimaryDiscovery()
			}()
			return protocol.ConnectionPrepareResult{
				OK:      true,
				Kind:    "restore",
				Status:  "restoring",
				Message: "Restoring host Wi-Fi",
			}, nil
		}
		return srv
	}

	if runtime.GOOS == "linux" || (runtime.GOOS == "android" && (p.Address.IsLoopback() || *loopbackPort > 0)) {
		go listenSidecarIngress(ctx, *state, newSrv())
	}
	go runRelayListener(ctx, *state, s, id, newSrv)
	if !directAgent() {
		go followPackages(ctx, *state, s)
		if runtime.GOOS == "linux" {
			go followGPUAccess(ctx, *state, s, installGPUAccess)
		}
		go followServerAddons(ctx, *state, s, newAlertDialer(s, id, *state, agentRoute))
	}
	// Find paired devices on a new network at once instead of after a failed dial; also
	// once at start, since peers may still hold this agent's address on an older network.
	onLANChange(func(l liveLAN) { rediscoverPeers(ctx, s, id, *state, l.Interface, l.CIDR) })
	go func() {
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			iface, cidr := agentRoute()
			rediscoverPeers(ctx, s, id, *state, iface, cidr)
		}
	}()
	refreshRoutes()
	lbPort := *loopbackPort
	if lbPort == 0 && !p.Address.IsLoopback() && *port > 0 {
		lbPort = *port
	}
	if appLoopback != nil {
		go func() { _ = newSrv().Serve(ctx, appLoopback) }()
	} else if lbPort > 0 && !p.Address.IsLoopback() {
		if lb, le := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(lbPort))); le == nil {
			defer lb.Close()
			go func() { _ = newSrv().Serve(ctx, lb) }()
		}
	}
	if watchAndroid {
		servePrimary := func(ln net.Listener) {
			serveCtx := primaryCtx
			go func() { _ = newSrv().Serve(serveCtx, netstats.Listen(agentActivity.track(ln), netstats.TransportLAN)) }()
		}
		servePrimary(ln)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				next, err := readAndroidAgentRoute(*state)
				if err != nil || next == androidRoute {
					continue
				}
				if err := next.useNetwork(); err != nil {
					continue
				}
				newLn, nextP, ok, detail, err := bindPrimary(next.Interface, next.CIDR)
				if err != nil {
					_ = androidRoute.useNetwork()
					continue
				}
				// The Android Network can change while the interface and IP stay the same.
				if next.Interface == androidRoute.Interface && next.CIDR == androidRoute.CIDR {
					lanChanged(liveLAN{Interface: next.Interface, CIDR: next.CIDR})
				}
				androidRoute = next
				publishListener(newLn, nextP, ok, detail)
				servePrimary(newLn)
			}
		}
	}
	if watchLAN {
		go func() { _ = newSrv().Serve(ctx, netstats.Listen(agentActivity.track(ln), netstats.TransportLAN)) }()
		ticker := time.NewTicker(2500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				refreshRoutes()
				dynMu.Lock()
				hasDyn := len(dynCancels) > 0
				dynMu.Unlock()
				if hasDyn {
					continue
				}
				ni, nc, rerr := resolveInterfaceCIDR(*iface)
				if rerr != nil {
					continue
				}
				if ni != activeIface || nc != activeCIDR {
					newLn, _, _, _, berr := bindPrimary(ni, nc)
					if berr == nil {
						fmt.Fprintf(os.Stderr, "{\"lan_rebound\":\"%s\",\"interface\":\"%s\"}\n", nc, ni)
						go func(l net.Listener) {
							_ = newSrv().Serve(ctx, netstats.Listen(agentActivity.track(l), netstats.TransportLAN))
						}(newLn)
					}
				}
			}
		}
	}
	return newSrv().Serve(ctx, netstats.Listen(agentActivity.track(ln), netstats.TransportLAN))
}

// agentMain runs the background agent (`covey agent …`).
func agentMain(args []string) {
	os.Args = append([]string{os.Args[0]}, args...)
	if err := runAgent(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
