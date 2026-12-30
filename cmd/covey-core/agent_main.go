package main

import (
	"context"
	"covey/internal/agentchat"
	"covey/internal/auth"
	"covey/internal/browserhost"
	"covey/internal/client"
	"covey/internal/discovery"
	"covey/internal/filesproviders"
	"covey/internal/linkctl"
	"covey/internal/migrate"
	netprocess "covey/internal/netgw/process"
	"covey/internal/netstats"
	"covey/internal/opgrant"
	"covey/internal/platform"
	"covey/internal/publicshare"
	"covey/internal/ring"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/synccontrol"
	"covey/internal/toolupdate"
	"covey/internal/transfer"
	"covey/internal/transport/direct"
	"covey/protocol"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	state := flag.String("state", "", "private state directory (required)")
	name := flag.String("name", "", "device name for first initialization")
	iface := flag.String("interface", "wlan0", "LAN interface")
	cidr := flag.String("lan-cidr", "", "this device's local LAN IPv4/CIDR (or auto)")
	port := flag.Int("port", 8731, "listen port")
	loopbackPort := flag.Int("loopback-port", 0, "optional loopback listen port for ADB/SSH tunnels (defaults to --port when >0)")
	noDiscovery := flag.Bool("no-discovery", false, "disable mDNS (diagnostic only)")
	systemTailnet := flag.Bool("system-tailnet", false, "also listen on existing system Tailscale IP; never reconfigure daemon")
	showVersion := flag.Bool("version", false, "print agent version JSON and exit")
	termuxFiles := flag.Bool("termux-home-files", false, "enable authorized file management in an unprivileged Termux Home")
	disableActions := flag.Bool("no-remote-actions", false, "disable approved agent diagnostics")
	disableAgentSSH := flag.Bool("no-agent-ssh", false, "disable mTLS agent SSH stream endpoint")
	disableTextShare := flag.Bool("no-text-share", false, "omit incoming text sharing from peer services")
	disableFolderSync := flag.Bool("no-folder-sync", false, "omit peer folder sync control")
	disablePublicShares := flag.Bool("no-public-shares", false, "do not serve owner-selected HTTP/FTP public shares")
	deferMigrations := flag.Bool("defer-migrations", false, "leave update migrations to the app, which runs them in the foreground (Android)")
	// A Server Agent that also relays runs the relay inside this process (relay_embed.go).
	relayName := flag.String("relay-name", "", "also run a Covey relay under this name inside the agent (Server Agent)")
	var relayFleets stringFlags
	flag.Var(&relayFleets, "relay-fleet", "owner device ID whose devices may use the embedded relay (repeatable)")
	relayListen := flag.String("relay-listen", "127.0.0.1:4317", "embedded relay address (loopback behind a reverse proxy)")
	relayState := flag.String("relay-state", "", "embedded relay state folder (signed policies, push tokens)")
	relayPushGateway := flag.String("relay-push-gateway", "", "embedded relay: push gateway address")
	relayPushClient := flag.String("relay-push-client", "", "embedded relay: Firebase client options for devices")
	followAndroid := flag.Bool("follow-android-network", false, "rebind the primary listener without stopping local chats")
	flag.Parse()
	if *showVersion {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"name":    "covey-core",
			"role":    "agent",
			"version": protocol.GoCoreVersion,
			"go":      runtime.Version(),
			"os":      runtime.GOOS,
			"arch":    runtime.GOARCH,
		})
	}
	if *termuxFiles && (runtime.GOOS != "android" || os.Geteuid() < 10000) {
		return errors.New("Termux file management requires an unprivileged Android app user")
	}
	if *state == "" {
		return fmt.Errorf("--state required")
	}
	watchAndroid := runtime.GOOS == "android" && *followAndroid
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
	if *deferMigrations {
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
	// a new pinning rule (such as the Tailscale route's host key alias) applies at once.
	if err := refreshIncludedSSHConfig(s, *state, id); err != nil {
		fmt.Fprintf(os.Stderr, "{\"ssh_config_error\":%q}\n", err.Error())
	}
	sharedFiles, err := transfer.OpenSharedFileInbox(*state)
	if err != nil {
		fmt.Fprintln(os.Stderr, "shared files inbox unavailable:", err)
	} else {
		defer sharedFiles.Close()
	}
	providers := &filesproviders.Registry{}
	defer providers.Close()
	exports, err := s.Exports()
	if err != nil {
		return err
	}
	if len(exports) == 0 {
		if home, he := os.UserHomeDir(); he == nil && home != "" {
			_ = s.Export("home", home)
		}
		_ = s.Export("filesystem", "/")
		if _, se := os.ReadDir("/storage/emulated/0"); se == nil {
			_ = s.Export("phone_storage", "/storage/emulated/0")
		}
		exports, _ = s.Exports()
	}
	if endpoint, token := os.Getenv("COVEY_DOCUMENTS_ENDPOINT"), os.Getenv("COVEY_DOCUMENTS_TOKEN"); endpoint != "" && token != "" {
		if slices.Contains(strings.Split(os.Getenv("COVEY_DOCUMENTS_KINDS"), ","), "saf") {
			provider, err := filesproviders.NewDocuments("saf", "saf", endpoint, token)
			if err != nil {
				return err
			}
			if err := s.ExportDocuments("saf", "saf"); err != nil {
				return err
			}
			if err := providers.Register(provider); err != nil {
				return err
			}
		}
	}
	for _, e := range exports {
		if strings.HasPrefix(e.Path, "android-documents://") {
			continue
		}
		f, err := filesproviders.NewNative(e.ID, e.Path)
		if err != nil {
			continue
		}
		if err = providers.Register(f); err != nil {
			f.Close()
			return err
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if *relayName != "" {
		go runEmbeddedRelay(ctx, embeddedRelay{name: *relayName, fleets: relayFleets, listen: *relayListen,
			state: *relayState, pushGateway: *relayPushGateway, pushClient: *relayPushClient})
	}
	defer cancel()
	go watchModuleChanges(ctx, *state, s)
	if runtime.GOOS == "linux" {
		go followGPUAccess(ctx, *state, s, installGPUAccess)
	}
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
	if !*disablePublicShares {
		// One agent per state directory serves the owner's explicit HTTP/FTP shares.
		go superviseModule(ctx, s, func() bool { return s.ModuleEnabled("public") }, nil, func(ctx context.Context) <-chan struct{} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				publicshare.Run(ctx, *state, func() []netip.Addr {
					primaryMu.Lock()
					defer primaryMu.Unlock()
					if currentPrimaryP == nil {
						return nil
					}
					return []netip.Addr{currentPrimaryP.Address}
				})
			}()
			return done
		})
	}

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
		writeLiveLAN(*state, newIface, newCIDR)
		if !dp.Address.IsLoopback() {
			client.SetAnnounce(newLn.Addr().String())
		} else {
			client.SetAnnounce("")
		}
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
	var syncManager *synccontrol.Manager
	if !*disableFolderSync {
		syncManager = synccontrol.New(ctx, *state, s, providers)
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
		status.AgentSSHEnabled = running && !*disableAgentSSH && policyErr == nil && policy["network_agent_ssh"] &&
			(runtime.GOOS != "linux" || os.Geteuid() != 0)
		status.AgentStatsSnapshot = sharedStats.Snapshot()
		_ = publisher.publish(status)
		// The app reads these while it shows traffic; this loop is fast only then.
		_ = netstats.Flush(*state)
	}
	// Records when counting started this boot, so the terminal's share starts from here.
	_, _ = netstats.Read(*state)
	netstats.AutoFlush(*state)
	deviceKey := startDeviceKey()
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
	// Chats belong to the main agent; Android's second (direct-link) agent leaves them alone.
	type activeChats struct {
		manager *agentchat.Manager
		handler http.Handler
		tools   *toolupdate.Manager
	}
	var active atomic.Pointer[activeChats]
	var chatHandler http.Handler
	if os.Getenv("COVEY_DIRECT_AGENT") != "1" {
		chatHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := active.Load()
			if current == nil {
				http.NotFound(w, r)
				return
			}
			current.handler.ServeHTTP(w, r)
		})
		onLANChange(func(liveLAN) {
			if current := active.Load(); current != nil && s.ModuleEnabled("agents.host") {
				current.tools.TriggerLANSync()
			}
		})
	}
	grants := opgrant.Open(*state)
	exposed := newExposer()
	server.SetOnSessionEnded(func() { agentActivity.extendHold(terminalWakeHold) })
	defer server.SetOnSessionEnded(nil)
	newSrv = func() *server.Server {
		srv := server.New(s, id, providers)
		srv.OnActivity = agentActivity.noteActivity
		srv.Operate = operateHooks(*state, grants, exposed)
		srv.Chat = chatHandler
		srv.Stats = sharedStats
		srv.Sync = syncManager
		srv.DisableTextShare = *disableTextShare
		srv.TermuxFiles = *termuxFiles
		srv.StateDir = *state
		srv.DisableAgentSSH = *disableAgentSSH
		srv.Alerts = receiveAlert(*state)
		srv.Ring = receiveRing(*state)
		srv.Agents = agentWatch(*state)
		srv.SharedFiles = sharedFiles
		if apk := os.Getenv("COVEY_APP_PACKAGE"); runtime.GOOS == "android" && filepath.IsAbs(apk) {
			srv.UpdatePackage = apk
		}
		if !*disableActions {
			srv.ActionState = *state
		}
		// Read from the settings file: a server that runs no Agents service is still a server.
		srv.ServerAgent = func() bool {
			role, _ := agentRole(*state)
			return (agentchat.Settings{Role: role}).ServerAgent()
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
	agentRoute := func() (string, string) {
		primaryMu.Lock()
		defer primaryMu.Unlock()
		if currentPrimaryP == nil {
			return activeIface, activeCIDR
		}
		return currentPrimaryP.Interface, netip.PrefixFrom(currentPrimaryP.Address, currentPrimaryP.Prefix.Bits()).String()
	}
	go runAlertOutbox(ctx, *state, s, id, agentRoute)
	if chatHandler != nil {
		go followServerAddons(ctx, *state, s, newAlertDialer(s, id, *state, agentRoute))
	}
	go browserhost.StopWhenIdle(ctx, *state)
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
	exposed.dial = func(ctx context.Context, peer string) (net.Conn, error) {
		iface, cidr := agentRoute()
		conn, _, err := dialAgentStream(ctx, client.DialAgentSSH, s, id, peer, *state, iface, cidr, "", "auto", "auto", false, "", "")
		return conn, err
	}
	if chatHandler != nil {
		supervisorDone := make(chan struct{})
		go func() {
			defer close(supervisorDone)
			superviseModule(ctx, s, func() bool { return s.ModuleEnabled("agents") }, func() bool {
				current := active.Load()
				return current != nil && current.manager.HasWorking()
			}, func(ctx context.Context) <-chan struct{} {
				chatMgr := newChatManager(*state)
				chatMgr.ProviderEnabled = s.ModuleEnabled
				chatMgr.DeviceKey = deviceKey
				tools := newToolUpdater(*state, chatMgr)
				handler := tools.Mount(chatMgr.Handler())
				chatDial := newAlertDialer(s, id, *state, agentRoute)
				chatMgr.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
					return peerJSON(ctx, chatDial, peer, method, path, in, out)
				}
				projectDial := newPeerDialer(s, id, *state, agentRoute, "lan", "")
				chatMgr.ProjectRequest = func(ctx context.Context, peer, method, path string, body io.Reader) (*http.Response, error) {
					return peerProjectRequest(ctx, projectDial, peer, method, path, body)
				}
				chatMgr.PeerName = func(peer string) string {
					if p, err := s.Peer(peer); err == nil {
						return p.Name
					}
					return ""
				}
				chatMgr.DeviceID = func() string { return id.ID }
				chatMgr.DeviceName = func() string { return id.Name }
				chatMgr.PeerOS = peerOSCache(chatDial)
				chatMgr.LocalRing = func(ctx context.Context, mode, message string) error {
					return receiveRing(*state)(ctx, ring.Event{Mode: mode, Message: message, From: "An agent chat", FromID: id.ID})
				}
				chatMgr.PeerKnownOS = func(peer string) string { return s.LastPeerContact(peer).OS }
				chatMgr.PeerKind = s.PeerKind
				chatMgr.PeerIDs = func() []string {
					list, err := s.Peers()
					if err != nil {
						return nil
					}
					var ids []string
					for _, p := range list {
						if p.Status == "paired" {
							ids = append(ids, p.ID)
						}
					}
					return ids
				}
				chatDone := make(chan struct{})
				chatUpgrade := func(ctx context.Context, peer string, keep func() bool) bool {
					return waitForDirect(ctx, s, id, peer, *state, agentRoute, keep)
				}
				tools.Peers = lanPeers{store: s, dial: newPeerDialer(s, id, *state, agentRoute, "lan", "")}
				active.Store(&activeChats{chatMgr, handler, tools})
				go func() {
					defer close(chatDone)
					defer active.Store(nil)
					defer agentActivity.setBusyCheck(nil)
					var services sync.WaitGroup
					services.Go(func() {
						runChatSocket(ctx, *state, handler, s, newRoutedPeerDialer(s, id, *state, agentRoute, "", ""), chatUpgrade, operatorGrantFor(grants, chatMgr))
					})
					services.Go(func() {
						superviseModule(ctx, s, func() bool { return s.ModuleEnabled("agents.host") }, nil, func(ctx context.Context) <-chan struct{} {
							done := make(chan struct{})
							go func() {
								defer close(done)
								env := chatMgr.Launcher.Environ()
								statuslinePath = envValueOf(env, "PATH")
								ensureStatuslinesIn(*state, envValueOf(env, "HOME"))
								tools.Run(ctx)
							}()
							return done
						})
					})
					chatMgr.Run(ctx)
					services.Wait()
				}()
				return chatDone
			})
		}()
		defer func() {
			cancel()
			select {
			case <-supervisorDone:
			case <-time.After(8 * time.Second):
			}
		}()
	}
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
