// The covey-core command line: run parses the global flags, opens the state and dispatches each subcommand, reaching paired devices over the selected transport.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/discovery"
	"covey/internal/features"
	"covey/internal/linkctl"
	"covey/internal/migrate"
	"covey/internal/netgw"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/netstats"
	"covey/internal/peerlink"
	"covey/internal/platform"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/tailnetipc"
	"covey/internal/transfer"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/internal/transport/relay"
	"covey/internal/transport/tailnet"
	"covey/internal/transport/tailscaled"
	"covey/internal/transport/wireguard"
	"covey/protocol"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cespare/xxhash/v2"
)

type command struct {
	selectedTransport   string
	state               *storage.Store
	identity            *auth.Identity
	provider            *direct.Provider
	endpoint            string
	ctx                 context.Context
	overlay             transport.Provider
	verifiedDevice      protocol.Device
	skipCachedEndpoints bool
	skipSavedLAN        bool
	// wakeFallback hands unreachable direct connects over to the Unified Network Gateway
	// (relay push wake + reconnect) for interactive peer commands (files, streaming, pull).
	wakeFallback  bool
	ifaceName     string
	cidrVal       string
	controlSocket string
	tailnetMode   string
	wgBackend     string
	wgTunnelOnly  bool
	// stateDir finds the Android app's gateway report for LAN guesses.
	stateDir string
}

type fileSendProgress struct {
	source io.Reader
	total  int64
	sent   int64
	last   time.Time
}

func (p *fileSendProgress) Read(buf []byte) (int, error) {
	n, err := p.source.Read(buf)
	p.record(int64(n))
	return n, err
}

func (p *fileSendProgress) record(n int64) {
	if n == 0 {
		return
	}
	p.sent += n
	now := time.Now()
	if p.sent == p.total || now.Sub(p.last) >= 250*time.Millisecond {
		p.last = now
		_ = json.NewEncoder(os.Stderr).Encode(map[string]int64{
			"sent_bytes": p.sent, "total_bytes": p.total,
		})
	}
}

func output(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
func (c *command) peer(name string) (storage.Peer, error) {
	peers, err := c.state.Peers()
	if err != nil {
		return storage.Peer{}, err
	}
	var found []storage.Peer
	for _, p := range peers {
		if p.ID == name || p.Name == name || protocol.DeviceDisplayName(p.Name) == name {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		return storage.Peer{}, errors.New("peer unknown or ambiguous; use the full device id")
	}
	if found[0].Status == "revoked" {
		return storage.Peer{}, storage.ErrDenied
	}
	return found[0], nil
}
func openOverlay(ctx context.Context, stateDir, controlSocket, tailnetMode string) (transport.Provider, error) {
	socket := controlSocket
	if socket == "" {
		socket = filepath.Join(stateDir, "tailnet", "control.sock")
	}
	if runtime.GOOS != "android" && tailnetMode != "app" {
		sys := &tailscaled.Provider{}
		st, e := sys.Status(ctx)
		if e == nil && st.State == "Running" {
			return sys, nil
		} else if tailnetMode == "system" {
			return nil, errors.New("system Tailscale unavailable")
		}
	}
	app := &tailnet.Provider{Control: tailnetipc.Client{Socket: socket}}
	if runtime.GOOS == "android" && tailnetMode == "auto" {
		app.SystemVPN = tailnet.NewAndroidVPN(os.Getenv("COVEY_SYSTEM_TAILNET_HANDLE"), os.Getenv("COVEY_SYSTEM_TAILNET_IP"))
	}
	return app, nil
}

// connect reaches a peer's agent and records the route it used for the app's link badge.
// When wakeFallback is enabled and the initial direct route fails with a transient/unreachable
// error (e.g. a phone entered deep Doze), it hands off to the Unified Network Gateway to wake
// the sleeping peer in the background and continue seamlessly.
func (c *command) connect(id string, authenticate bool) (*client.Client, transport.Candidate, error) {
	cl, v, err := c.connectRoute(id, authenticate)
	if err != nil && c.wakeFallback && netgw.IsTransientLinkError(err) && !netgw.IsNoPushWake(c.ctx) && c.ctx.Err() == nil {
		if gcl, gv, gerr := c.connectViaGateway(id, authenticate); gerr == nil {
			cl, v, err = gcl, gv, nil
		}
	}
	if err == nil {
		c.recordConnectLink(id, v)
		if authenticate && c.verifiedDevice.ID == id {
			os, kind := "", ""
			if c.verifiedDevice.Capabilities != nil {
				os, kind = c.verifiedDevice.Capabilities.OS, c.verifiedDevice.Capabilities.Kind
			}
			c.state.RecordPeerContact(id, v.Transport, os, time.Now())
			notePeerKind(c.state, c.stateDir, id, kind)
		}
	}
	return cl, v, err
}

// connectViaGateway wakes a sleeping peer through the unified network gateway (relay FCM push
// when direct routes are unreachable), preferring direct LAN again once awake if on the same LAN.
func (c *command) connectViaGateway(id string, authenticate bool) (*client.Client, transport.Candidate, error) {
	gwCtx := netgw.WithFeature(c.ctx, "files")
	if err := netgw.CheckDial(gwCtx, c.state, id); err != nil {
		return nil, transport.Candidate{}, err
	}
	rp, ok := relayProvider(c.state, c.identity)
	if !ok {
		return nil, transport.Candidate{}, errors.New("covey-relay unavailable for wake")
	}
	policy, err := c.state.NetworkPolicy(gwCtx, nil)
	if err != nil || !netgw.AllowsTransport(policy, relay.ID) {
		return nil, transport.Candidate{}, errors.New("covey-relay disabled in Network settings")
	}
	cand := transport.Candidate{
		DeviceID:  id,
		Endpoint:  relay.EndpointHost,
		Transport: relay.ID,
		PathKind:  "relay",
		Cost:      rp.NetworkCost(transport.Candidate{}),
	}
	rcl := client.New(c.identity, c.state, rp, cand)
	var device protocol.Device
	start := time.Now()
	if err := rcl.JSON(gwCtx, "/v1/device", nil, &device); err != nil {
		rcl.Close()
		return nil, transport.Candidate{}, err
	}
	if device.ID != id || device.Version != 1 {
		rcl.Close()
		return nil, transport.Candidate{}, errors.New("authenticated identity mismatch")
	}
	cand.RTT = time.Since(start)
	c.verifiedDevice = device
	// Peer is now awake! If we have a local LAN interface, give its freshly woken LAN listener
	// a brief chance to answer so heavy file browsing/transfers run directly on LAN.
	if c.provider != nil && c.selectedTransport == "lan" {
		lanProbe := *c
		lanProbe.endpoint = ""
		pctx, pcancel := context.WithTimeout(c.ctx, 1800*time.Millisecond)
		lanProbe.ctx = pctx
		lcl, lv, lerr := lanProbe.raceRoute(id, c.provider.Interface+":"+c.provider.Address.String()+":"+c.provider.Prefix.String())
		pcancel()
		if lerr == nil {
			rcl.Close()
			c.verifiedDevice = lanProbe.verifiedDevice
			noteDirectWorks(c.stateDir, id)
			return lcl, lv, nil
		}
	}
	return rcl, cand, nil
}

func (c *command) connectRoute(id string, authenticate bool) (*client.Client, transport.Candidate, error) {
	if c.overlay != nil {
		if c.endpoint == "" {
			return nil, transport.Candidate{}, errors.New("select this device's verified tailnet endpoint first")
		}
		v, err := c.overlay.Probe(c.ctx, transport.Candidate{DeviceID: id, Endpoint: c.endpoint, Transport: c.overlay.ID()})
		if err != nil {
			return nil, v, err
		}
		cl := client.New(c.identity, c.state, c.overlay, v)
		if authenticate {
			var device protocol.Device
			start := time.Now()
			if err = cl.JSON(c.ctx, "/v1/device", nil, &device); err != nil {
				cl.Close()
				return nil, v, err
			}
			if v.RTT == 0 {
				v.RTT = time.Since(start)
			}
			if device.ID != id {
				cl.Close()
				return nil, v, errors.New("tailnet endpoint Covey key mismatch")
			}
			c.verifiedDevice = device
		}
		return cl, v, nil
	}

	candidates := []transport.Candidate{}
	network := c.provider.Interface + ":" + c.provider.Address.String() + ":" + c.provider.Prefix.String()
	if authenticate && c.endpoint == "" && c.selectedTransport == "lan" && !c.skipSavedLAN {
		return c.raceRoute(id, network)
	}
	if authenticate && c.endpoint == "" && !c.skipCachedEndpoints {
		cached, err := c.state.CachedEndpoints(id, network)
		if err != nil {
			return nil, transport.Candidate{}, err
		}
		for _, ep := range cached {
			v := transport.Candidate{DeviceID: id, Endpoint: ep, Interface: c.provider.Interface, Transport: c.provider.ID(), Direct: true, Observed: time.Now(), Cost: c.provider.NetworkCost(transport.Candidate{})}
			cl := client.New(c.identity, c.state, c.provider, v)
			var device protocol.Device
			start := time.Now()
			err := cl.JSON(c.ctx, "/v1/device", nil, &device)
			if err == nil && device.ID == id && device.Version == 1 {
				v.RTT = time.Since(start)
				c.verifiedDevice = device
				return cl, v, nil
			}
			cl.Close()
		}
	}
	if c.endpoint != "" {
		candidates = append(candidates, transport.Candidate{DeviceID: id, Endpoint: c.endpoint, Interface: c.provider.Interface, Transport: c.provider.ID(), Direct: true, Observed: time.Now(), Cost: c.provider.NetworkCost(transport.Candidate{})})
	} else {
		all, err := c.provider.DiscoverCandidates(c.ctx)
		if err != nil {
			return nil, transport.Candidate{}, err
		}
		for _, v := range all {
			if v.DeviceID == id {
				candidates = append(candidates, v)
			}
		}
		if len(candidates) == 0 && c.selectedTransport == "lan" && !c.skipSavedLAN {
			if savedConn, ce := c.state.Connection(id, nil); ce == nil && savedConn.LanEndpoint != "" && c.provider.Check(savedConn.LanEndpoint) == nil {
				candidates = append(candidates, transport.Candidate{
					DeviceID:  id,
					Endpoint:  savedConn.LanEndpoint,
					Interface: c.provider.Interface,
					Transport: c.provider.ID(),
					Direct:    true,
					Observed:  time.Now(),
					Cost:      c.provider.NetworkCost(transport.Candidate{}),
				})
			}
		}
	}
	var last error
	for _, v := range candidates {
		if c.selectedTransport == "adb" || c.selectedTransport == "ssh" {
			v.Transport = c.selectedTransport
		}
		cl := client.New(c.identity, c.state, c.provider, v)
		if authenticate {
			var device protocol.Device
			start := time.Now()
			err := cl.JSON(c.ctx, "/v1/device", nil, &device)
			if err != nil {
				last = err
				cl.Close()
				continue
			}
			if device.ID != id || device.Version != 1 {
				last = errors.New("authenticated identity mismatch")
				cl.Close()
				continue
			}
			v.RTT = time.Since(start)
			c.verifiedDevice = device
			if err = c.state.CacheEndpoint(id, network, v.Endpoint); err != nil {
				cl.Close()
				return nil, transport.Candidate{}, err
			}
		}
		return cl, v, nil
	}
	if last != nil {
		return nil, transport.Candidate{}, last
	}
	return nil, transport.Candidate{}, errors.New("device not found on this LAN")
}

// routeHit is a verified LAN client from raceRoute.
type routeHit struct {
	cl     *client.Client
	cand   transport.Candidate
	device protocol.Device
}

func (h routeHit) Close() { h.cl.Close() }

// raceRoute finds the peer on this LAN: endpoints verified in the last 30 s first (unless
// skipped), the saved LAN endpoint, every saved address on this subnet, guesses on the
// well-known port and mDNS, raced; each is verified by the peer's pinned key.
func (c *command) raceRoute(id, network string) (*client.Client, transport.Candidate, error) {
	var explicit []string
	if !c.skipCachedEndpoints {
		if cached, err := c.state.CachedEndpoints(id, network); err == nil {
			explicit = append(explicit, cached...)
		}
	}
	if savedConn, err := c.state.Connection(id, nil); err == nil {
		explicit = append(explicit, savedConn.LanEndpoint)
	}
	hit, _, err := raceLAN(c.ctx, c.state, id, c.stateDir, c.provider, explicit,
		func(ctx context.Context, v transport.Candidate) (routeHit, error) {
			cl := client.New(c.identity, c.state, c.provider, v)
			var device protocol.Device
			start := time.Now()
			if err := cl.JSON(ctx, "/v1/device", nil, &device); err != nil {
				cl.Close()
				return routeHit{}, err
			}
			if device.ID != id || device.Version != 1 {
				cl.Close()
				return routeHit{}, errors.New("authenticated identity mismatch")
			}
			v.RTT = time.Since(start)
			return routeHit{cl: cl, cand: v, device: device}, nil
		})
	if err != nil {
		return nil, transport.Candidate{}, err
	}
	c.verifiedDevice = hit.device
	return hit.cl, hit.cand, nil
}

func isManualLAN(iface string) bool {
	for _, prefix := range []string{"p2p", "cvp2p", "ap", "swlan", "rndis"} {
		if strings.HasPrefix(iface, prefix) {
			return true
		}
	}
	return false
}

func run() error {
	if err := platform.BindNetwork(); err != nil {
		return err
	}
	state := flag.String("state", "", "private state directory (required)")
	iface := flag.String("interface", "wlan0", "LAN interface")
	cidr := flag.String("lan-cidr", "", "this device's local LAN IPv4/CIDR")
	endpoint := flag.String("endpoint", "", "diagnostic explicit endpoint (normal use discovers by identity)")
	transportID := flag.String("transport", "lan", "lan, adb, ssh, or explicitly selected tailnet")
	controlSocket := flag.String("tailnet-socket", "", "private app-only tsnet control socket")
	tailnetMode := flag.String("tailnet-mode", "auto", "auto prefers existing system tailscaled; app explicitly selects tsnet")
	wgBackend := flag.String("wg-backend", wireguard.BackendAuto, "WireGuard backend: auto, userspace, or kernel")
	wgTunnelOnly := flag.Bool("wireguard-tunnel-only", false, "use only the configured WireGuard tunnel")
	// Accepted and ignored: every route is allowed. Saved SSH configs and older
	// apps still pass these.
	for _, name := range []string{"approve-remote", "allow-route-fallback"} {
		flag.Bool(name, false, "ignored; kept for older SSH configs")
	}
	syncApproved := flag.Bool("approve-sync", false, "the user started this Sync session")
	followDirect := flag.Bool("follow-direct", false, "agent-ssh-proxy: end a relay stream once a direct route answers, so a reconnecting terminal goes direct")
	manualLANContext := flag.Bool("manual-lan-context", false, "exclude a manual local link from alternate-route resume")
	requirePullPolicy := flag.Bool("require-pull-network-policy", false, "require live Android policy for a download")
	flag.Parse()
	a := flag.Args()
	g := &cliFlags{state: state, iface: iface, cidr: cidr, endpoint: endpoint, transportID: transportID, controlSocket: controlSocket,
		tailnetMode: tailnetMode, wgBackend: wgBackend, wgTunnelOnly: wgTunnelOnly, syncApproved: syncApproved,
		followDirect: followDirect, manualLANContext: manualLANContext, requirePullPolicy: requirePullPolicy}
	if len(a) > 0 && a[0] == "version" {
		return output(map[string]any{
			"name":     "covey-core",
			"version":  protocol.GoCoreVersion,
			"go":       runtime.Version(),
			"os":       runtime.GOOS,
			"arch":     runtime.GOARCH,
			"software": protocol.LocalSoftware(),
		})
	}
	if len(a) > 0 && a[0] == "self-install" {
		return selfInstallCommand(*state, a[1:])
	}
	if *state == "" || len(a) == 0 {
		return errors.New("usage: covey-core --state DIR [--interface wlan0 --lan-cidr LOCAL/24] init|identity|export|invite|peers|approve|revoke|discover|pair|finish|roots|list|stat|pull|resolve")
	}
	if err := runProgram(*state, a); err != errBuiltIn {
		return err
	}
	if a[0] != "agent" {
		// A command started before a network change (a terminal's reconnect, a resumed
		// transfer) follows the agent to the network it is on now.
		*iface, *cidr = currentLAN(*state, *iface, *cidr)
	}
	if a[0] == "checksum" {
		if len(a) != 2 {
			return errors.New("checksum FILE (or - for stdin)")
		}
		var input io.Reader = os.Stdin
		if a[1] != "-" {
			f, e := os.Open(a[1])
			if e != nil {
				return e
			}
			defer f.Close()
			input = f
		}
		h := xxhash.New()
		n, e := io.Copy(h, input)
		if e != nil {
			return e
		}
		return output(map[string]any{"algorithm": "xxh64", "xxh64": fmt.Sprintf("%016x", h.Sum64()), "bytes": n})
	}

	if a[0] == "publish-local" {
		if len(a) != 3 {
			return errors.New("publish-local STAGED_DATA DESTINATION")
		}
		if err := transfer.PublishLocal(a[1], a[2]); err != nil {
			return err
		}
		return output(map[string]string{"destination": a[2], "status": "published"})
	}

	if a[0] == "move-local-no-replace" {
		if len(a) != 3 {
			return errors.New("move-local-no-replace SOURCE DESTINATION")
		}
		if err := transfer.MoveLocalNoReplace(a[1], a[2]); err != nil {
			return err
		}
		return output(true)
	}

	if a[0] == "tsnet-proxy" {
		if len(a) < 2 || len(a) > 3 {
			return errors.New("tsnet-proxy HOST [PORT]")
		}
		targetHost := a[1]
		targetPort := "22"
		targetAddr := a[1]
		if len(a) == 3 {
			targetPort = a[2]
			targetAddr = net.JoinHostPort(a[1], a[2])
		} else if h, p, spErr := net.SplitHostPort(a[1]); spErr == nil {
			targetHost = h
			targetPort = p
		}
		socket := *controlSocket
		if socket == "" {
			socket = filepath.Join(*state, "tailnet", "control.sock")
		}
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		var conn net.Conn
		var err error
		if runtime.GOOS != "android" && *tailnetMode != "app" {
			if _, statErr := os.Stat(socket); os.IsNotExist(statErr) {
				qCtx, qCancel := context.WithTimeout(sigCtx, 4*time.Second)
				st, stErr := (&tailscaled.Provider{}).Status(qCtx)
				qCancel()
				if stErr == nil {
					if resolvedIP := tailnetResolveIP(st, targetHost); resolvedIP != "" {
						conn, err = (&gwsocket.Dialer{Timeout: 8 * time.Second}).DialContext(sigCtx, "tcp", net.JoinHostPort(resolvedIP, targetPort))
					}
				}
			}
		}
		if conn == nil && err == nil {
			_, conn, err = (tailnetipc.Client{Socket: socket}).Exchange(sigCtx, tailnetipc.Request{
				Operation:    "stream",
				Target:       targetAddr,
				Purpose:      "termux",
				LegacyStream: true,
			})
		}
		if err != nil {
			return err
		}
		defer conn.Close()
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(conn, os.Stdin)
			if cw, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = cw.CloseWrite()
			}
			close(done)
		}()
		_, _ = io.Copy(os.Stdout, conn)
		_ = conn.Close()
		<-done
		return nil
	}

	if a[0] == "tsnet-match" {
		if len(a) != 2 {
			return errors.New("tsnet-match HOST")
		}
		socket := *controlSocket
		if socket == "" {
			socket = filepath.Join(*state, "tailnet", "control.sock")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if runtime.GOOS != "android" && *tailnetMode != "app" {
			if _, statErr := os.Stat(socket); os.IsNotExist(statErr) {
				if st, stErr := (&tailscaled.Provider{}).Status(ctx); stErr == nil && tailnetHostMatches(st, a[1]) {
					return nil
				}
			}
		}
		st, _, err := (tailnetipc.Client{Socket: socket}).Exchange(ctx, tailnetipc.Request{
			Operation: "status",
		})
		if err == nil && tailnetHostMatches(st, a[1]) {
			return nil
		}
		os.Exit(1)
	}

	if a[0] == "network-process" {
		return networkProcessCommand(*state, a[1:])
	}

	if a[0] == "app-update" {
		return appUpdateCommand(*state, a)
	}

	if a[0] == "agent-service" {
		return agentServiceCommand(a[1:])
	}
	if a[0] == "linux-integrate" {
		return linuxIntegrateCommand(*state, a[1:])
	}
	if a[0] == "gui" {
		return guiCommand(*state, a[1:])
	}
	if a[0] == "gpu-access" {
		return gpuAccessCommand(*state, a[1:])
	}
	if a[0] == "program-features" {
		return programFeaturesCommand(*state)
	}
	if a[0] == "app-cache" {
		return appCacheCommand(*state, a[1:], os.Stdin)
	}

	if a[0] == "netstats" {
		return netstatsCommand(*state, a[1:])
	}
	if a[0] == "metered" {
		return meteredCommand(*state, a[1:])
	}

	if run := earlyCommands[a[0]]; run != nil {
		if err := run(g, a); err != errNotEarly {
			return err
		}
	}
	netstats.SetDefaultService(cliTrafficService(a[0]))
	netstats.SetTerminalCommand(cliTerminalCommand(a[0]))
	defer startTrafficFlush(*state)()
	peerlink.Configure(*state, cliTrafficService(a[0]))
	defer peerlink.Release()
	if relayAffectingCommands[a[0]] {
		defer touchAgentWake(*state, agentWakeRelay)
	}
	if a[0] == "shell-user" {
		// `shudo`: no store access; the Covey app runs the command.
		os.Exit(shellUserCommand(*state, a[1:]))
	}

	s, err := storage.Open(*state)
	if err != nil {
		return err
	}
	defer s.Close()
	if a[0] == "packages" {
		return packagesCommand(*state, a[1:])
	}
	if a[0] == "modules" {
		return moduleCommand(*state, s, a[1:])
	}
	if a[0] == "install" || a[0] == "remove" {
		return installCommand(*state, s, a)
	}
	if required := moduleCommands[a[0]]; required != "" && !s.ModuleEnabled(required) {
		d, _ := features.Find(required)
		return fmt.Errorf("turn on %s in Settings → Add-ons first", d.Name)
	}
	name := ""
	var initRelays []string
	homeOnly := false
	if a[0] == "init" {
		usage := errors.New("init NAME [--home-only] [--relay HOST ...]")
		if len(a) < 2 {
			return usage
		}
		for i := 2; i < len(a); i++ {
			switch {
			case a[i] == "--home-only":
				homeOnly = true
			case a[i] == "--relay" && i+1 < len(a):
				initRelays = append(initRelays, a[i+1])
				i++
			default:
				return usage
			}
		}
		name = a[1]
	}
	id, err := auth.Load(s, name)
	if err != nil {
		return err
	}
	if run := storeCommands[a[0]]; run != nil {
		return run(g, s, id, a)
	}
	switch a[0] {
	case "server-addons":
		if len(a) == 1 || len(a) == 2 && a[1] == "retry" {
			return serverAddonsList(*state, s, len(a) == 2)
		}
	case "monitor-access":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("monitor-access PEER [on|off]")
		}
		var update *bool
		if len(a) == 3 {
			if a[2] != "on" && a[2] != "off" {
				return errors.New("expected on or off")
			}
			v := a[2] == "on"
			update = &v
		}
		allowed, e := s.MonitorAccess(a[1], update)
		if e != nil {
			return e
		}
		return output(map[string]bool{"allowed": allowed})
	case "doctor":
		return doctorCommand(s, id, *state, a[1:])
	case "ssh-names", "ssh-name":
		return sshNameCommand(s, *state, id, a)
	case "ssh-config":
		return sshConfigCommand(s, *state, id, a)
	case "ssh":
		return coveySSHExec(s, *state, a)
	case "ssh-name-unresolved":
		if len(a) != 2 {
			return errors.New("ssh-name-unresolved HOST")
		}
		if sshNameUnresolved(a[1]) {
			return nil
		}
		os.Exit(1)
	case "agent-ssh-match":
		if len(a) != 2 {
			return errors.New("agent-ssh-match HOST")
		}
		if _, ok := matchAgentSSHPeer(s, a[1]); ok {
			return nil
		}
		os.Exit(1)
	case "peer-status":
		if len(a) != 3 || (a[2] != "local" && a[2] != "check" && a[2] != "refresh" && a[2] != "seen") {
			return errors.New("peer-status PEER local|check|refresh|seen")
		}
		peer, err := (&command{state: s}).peer(a[1])
		if err != nil || peer.Status != "paired" {
			return storage.ErrDenied
		}
		if a[2] == "seen" {
			return output(peerContactReading(s, *state, peer.ID))
		}
		mode := peerStatusMode(a[2])
		budget := 3 * time.Second
		switch mode {
		case peerStatusCheck:
			if s.LastPeerContact(peer.ID).OS == "" {
				budget = 25 * time.Second
			} else {
				budget = 20 * time.Second
			}
		case peerStatusRefresh:
			budget = 25 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		peerEndpoint = agentEndpoint(*state)
		if *cidr == "" {
			if lanIface, lanCIDR := agentLANContext(*state); lanCIDR != "" {
				*iface, *cidr = lanIface, lanCIDR
			} else if runtime.GOOS != "android" {
				if lanIface, lanCIDR, err := resolveInterfaceCIDR(*iface); err == nil {
					*iface, *cidr = lanIface, lanCIDR
				}
			}
		}
		reading, err := readPeerStatus(ctx, s, id, peer.ID, *state, *iface, *cidr, mode)
		if err != nil {
			return err
		}
		return output(reading)
	case "update-offers":
		// Newer app versions that paired devices offered to this device.
		if len(a) == 3 && a[1] == "dismiss" {
			return outputOr(server.EditUpdateOffers(*state, func(offers []server.UpdateOffer) []server.UpdateOffer {
				return slices.DeleteFunc(offers, func(o server.UpdateOffer) bool { return o.PeerID == a[2] })
			}), true)
		}
		return output(server.ReadUpdateOffers(*state))
	case "link":
		if len(a) != 2 {
			return errors.New("link PEER")
		}
		peerID := a[1]
		if p, e := (&command{state: s}).peer(a[1]); e == nil {
			peerID = p.ID
		}
		return linkCommand(*state, peerID)
	case "connection":
		if len(a) < 2 || len(a) > 5 {
			return errors.New("connection PEER_ID [-|lan|tailnet|adb|ssh ENDPOINT [allow-internet-and-relays]]")
		}
		var change *storage.Connection
		if len(a) > 2 {
			if a[2] == "-" {
				data, e := io.ReadAll(io.LimitReader(os.Stdin, 8192))
				if e != nil {
					return e
				}
				var parsed storage.Connection
				if e = json.Unmarshal(data, &parsed); e != nil {
					return e
				}
				change = &parsed
			} else {
				change = &storage.Connection{Transport: a[2]}
				if a[2] == "tailnet" {
					if len(a) < 4 {
						return errors.New("Tailscale connection requires an endpoint")
					}
					change.Endpoint = a[3]
				} else if a[2] == "adb" || a[2] == "ssh" {
					if len(a) < 4 {
						return errors.New("ADB/SSH connection requires 127.0.0.1:port")
					}
					change.Endpoint = a[3]
				}
			}
		}
		if change != nil {
			if prev, pe := s.Connection(a[1], nil); pe == nil && change.Transport != prev.Transport && change.LastMiBPerSecond == prev.LastMiBPerSecond {
				change.LastMiBPerSecond = 0
			}
		}
		v, e := s.Connection(a[1], change)
		if e != nil {
			return e
		}
		return output(v)
	case "tailnet":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("tailnet status|login|logout|probe|stop [TAILNET_IP]")
		}
		if runtime.GOOS != "android" && *tailnetMode != "app" {
			sys := &tailscaled.Provider{}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			st, e := sys.Status(ctx)
			cancel()
			if e == nil {
				if a[1] != "status" {
					return errors.New("existing system Tailscale is managed externally; Covey only reads/probes it")
				}
				return output(st)
			}
			if *tailnetMode == "system" {
				return e
			}
		}
		socket := *controlSocket
		if socket == "" {
			socket = filepath.Join(*state, "tailnet", "control.sock")
		}
		target := ""
		if len(a) == 3 {
			target = a[2]
		}
		v, _, err := (tailnetipc.Client{Socket: socket}).Exchange(context.Background(), tailnetipc.Request{Operation: a[1], Target: target})
		if err != nil {
			return err
		}
		if a[1] == "status" {
			v.Mode = "app"
		}
		return output(v)
	case "theme":
		if len(a) > 2 {
			return errors.New("theme [system|light|dark|amoled|amoled-green|amoled-red|matte|circuit|pack]")
		}
		value := ""
		if len(a) == 2 {
			value = a[1]
		}
		selected, e := s.Theme(value)
		if e != nil {
			return e
		}
		return output(map[string]string{"theme": selected})
	case "init":
		if len(initRelays) > 0 {
			// Install-time relays: the agent connects to them as soon as it starts.
			rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer rcancel()
			for _, host := range initRelays {
				if _, _, err := addRelayHost(rctx, s, id, host, ""); err != nil {
					return fmt.Errorf("identity created, but relay %s: %w", host, err)
				}
			}
		}
		if homeOnly {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			if err := s.Export("home", home); err != nil {
				return err
			}
		} else if ex, e := s.Exports(); e == nil && len(ex) == 0 {
			if runtime.GOOS != "android" {
				if home, he := os.UserHomeDir(); he == nil && home != "" {
					_ = s.Export("home", home)
				}
				_ = s.Export("filesystem", "/")
			} else {
				if _, se := os.ReadDir("/storage/emulated/0"); se == nil {
					_ = s.Export("phone_storage", "/storage/emulated/0")
				}
				if _, te := os.ReadDir("/data/data/com.termux/files/home"); te == nil {
					_ = s.Export("termux_home", "/data/data/com.termux/files/home")
				}
			}
		}
		return output(protocol.Device{Version: 1, ID: id.ID, Name: id.Name, Features: localFeatures(s)})
	case "identity":
		return output(protocol.Device{Version: 1, ID: id.ID, Name: id.Name, Features: localFeatures(s)})
	case "networks":
		interfaces, e := net.Interfaces()
		if e != nil {
			return e
		}
		out := []map[string]string{}
		for _, i := range interfaces {
			if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, e := i.Addrs()
			if e != nil {
				continue
			}
			for _, a := range addrs {
				ip, _, e := net.ParseCIDR(a.String())
				if e == nil && ip.To4() != nil && ip.IsPrivate() {
					out = append(out, map[string]string{"interface": i.Name, "cidr": a.String()})
				}
			}
		}
		return output(out)
	case "export":
		if len(a) != 3 {
			return errors.New("export ROOT_ID DIRECTORY (restart agent to apply)")
		}
		if err = s.Export(a[1], a[2]); err != nil {
			return err
		}
		return output(map[string]string{"status": "export_registered", "root": a[1]})
	case "invite":
		compact, manual, relayClass := false, false, ""
		for i := 1; i < len(a); i++ {
			switch {
			case a[i] == "--code":
				compact = true
			case a[i] == "--manual":
				manual = true
			case a[i] == "--relay-class" && i+1 < len(a):
				relayClass = a[i+1]
				i++
			default:
				return errors.New("invite [--code] [--manual] [--relay-class limited|trusted|off]")
			}
		}
		inv, e := id.Invite(s)
		if e != nil {
			return e
		}
		if manual {
			// The owner approves this request by hand (install over SSH picks the roots itself).
			if e = s.MarkInviteManual(inv.Token); e != nil {
				return e
			}
		}
		inv.LANEndpoint = invitationLANEndpoint(*state, *iface, *cidr)
		if runtime.GOOS == "android" {
			inv.TailnetEndpoint = invitationTailnetEndpoint(*state)
		}
		if compact {
			code, err := protocol.InvitationCode(inv)
			if err != nil {
				return err
			}
			// Short codes have no room for relays; use the JSON invitation to pair over a relay.
			return output(map[string]any{"code": code, "id": inv.ID, "expires": inv.Expires})
		}
		if err := addInvitationRelay(context.Background(), s, id, &inv, relayClass); err != nil {
			return err
		}
		return output(inv)
	case "rename-peer":
		if len(a) != 3 {
			return errors.New("rename-peer PEER NAME")
		}
		if err := s.RenamePeer(a[1], a[2]); err != nil {
			return err
		}
		return output(map[string]string{"name": strings.TrimSpace(a[2])})
	case "migrate":
		switch {
		case len(a) == 1:
			return output(runMigrations(context.Background(), s, *state))
		case len(a) == 2 && a[1] == "--pending":
			steps, fresh, err := migrate.Pending(s)
			if err != nil {
				return err
			}
			return output(map[string]any{"version": protocol.AppVersion, "fresh": fresh, "pending": steps})
		default:
			return errors.New("migrate [--pending]")
		}
	case "firewall":
		return firewallCommand(s, a[1:])
	case "terminal-usage":
		ctx := context.Background()
		switch len(a) {
		case 1:
			usage, err := s.TerminalUsage(ctx)
			if err != nil {
				return err
			}
			return output(usage)
		case 2:
			if err := s.RecordTerminalUse(ctx, a[1]); err != nil {
				return err
			}
			return output(true)
		default:
			return errors.New("terminal-usage [DEVICE_ID]")
		}
	case "peers":
		peers, e := s.Peers()
		if e != nil {
			return e
		}
		type peerSummary struct {
			storage.Peer
			AdvertisedName string   `json:"advertised_name,omitempty"`
			SSHTarget      string   `json:"ssh_target,omitempty"`
			Tags           []string `json:"tags,omitempty"`
			IntroducedBy   string   `json:"introduced_by,omitempty"`
			// Kind is the device kind the peer last reported (protocol.DeviceKindServer).
			Kind string `json:"kind,omitempty"`
		}
		summaries := make([]peerSummary, 0, len(peers))
		for _, peer := range peers {
			peer.Name = protocol.DeviceDisplayName(peer.Name)
			peer.Addresses, e = s.EndpointRecords(peer.ID)
			if e != nil {
				return e
			}
			summary := peerSummary{Peer: peer}
			if peer.Alias != "" {
				summary.AdvertisedName = peer.Name
				summary.Name = peer.Alias
			}
			if tags, tagErr := s.PeerTags(context.Background(), peer.ID); tagErr == nil && len(tags) > 0 {
				summary.Tags = tags
			}
			summary.IntroducedBy = s.IntroducedBy(context.Background(), peer.ID)
			summary.Kind = s.PeerKind(peer.ID)
			if peer.Status == "paired" {
				if profile, err := s.PeerSSH(peer.ID, nil); err == nil && profile.Host != "" {
					port := profile.Port
					if port <= 0 {
						port = 22
					}
					summary.SSHTarget = net.JoinHostPort(strings.Trim(profile.Host, "[]"), strconv.Itoa(port))
					if profile.User != "" {
						summary.SSHTarget = profile.User + "@" + summary.SSHTarget
					}
				}
			}
			summaries = append(summaries, summary)
		}
		return output(summaries)
	case "share-text-access", "share-file-access", "sync-control-access", "sync-remote-access", "termux-files-access":
		if len(a) < 2 || len(a) > 3 {
			return fmt.Errorf("%s PEER [allow|deny]", a[0])
		}
		peer, e := s.Peer(a[1])
		if e != nil {
			return e
		}
		var update *bool
		if len(a) == 3 {
			if a[2] != "allow" && a[2] != "deny" {
				return fmt.Errorf("%s PEER [allow|deny]", a[0])
			}
			value := a[2] == "allow"
			update = &value
		}
		access := s.TextShareAccess
		if a[0] == "share-file-access" {
			access = s.FileShareAccess
		}
		if a[0] == "sync-control-access" {
			access = s.SyncControlAccess
		}
		if a[0] == "sync-remote-access" {
			access = s.SyncRemoteAccess
		}
		if a[0] == "termux-files-access" {
			access = s.TermuxFilesAccess
		}
		allowed, e := access(peer.ID, update)
		if e != nil {
			return e
		}
		return output(map[string]bool{"allowed": allowed})
	case "approve":
		if len(a) < 2 || len(a) > 5 {
			return errors.New("approve FULL_DEVICE_ID [ROOT_IDS_COMMA_SEPARATED] [TTL=24h] [BYTE_QUOTA=10737418240]")
		}
		roots := []string{}
		if len(a) > 2 && a[2] == "all" {
			ex, exErr := s.Exports()
			if exErr != nil {
				return exErr
			}
			for _, e := range ex {
				roots = append(roots, e.ID)
			}
		} else if len(a) > 2 && a[2] != "" {
			roots = strings.Split(a[2], ",")
		}
		ttl := 24 * time.Hour
		if len(a) > 3 {
			ttl, err = time.ParseDuration(a[3])
			if err != nil {
				return err
			}
		}
		quota := int64(10 << 30)
		if len(a) > 4 {
			if _, err = fmt.Sscan(a[4], &quota); err != nil {
				return err
			}
		}
		if err = s.Approve(a[1], roots, ttl, quota); err != nil {
			return err
		}
		return output(map[string]string{"status": "approved", "id": a[1]})
	case "revoke":
		if len(a) != 2 {
			return errors.New("revoke FULL_DEVICE_ID")
		}
		if err = s.Revoke(a[1]); err != nil {
			return err
		}
		return output(map[string]string{"status": "revoked"})
	case "remove":
		if len(a) != 2 {
			return errors.New("remove FULL_DEVICE_ID")
		}
		if err = s.RemovePeer(a[1]); err != nil {
			return err
		}
		return output(map[string]string{"status": "removed"})
	case "link-operation":
		if len(a) != 2 && len(a) != 5 && len(a) != 4 {
			return errors.New("link-operation PEER [begin KIND ROLE | STAGE ID]")
		}
		action, kind, role, opID := "", "", "", ""
		if len(a) == 5 {
			action = a[2]
			if action != "begin" {
				return errors.New("expected begin")
			}
			kind = a[3]
			role = a[4]
		}
		if len(a) == 4 {
			action = a[2]
			if action == "begin" {
				return errors.New("begin requires kind and role")
			}
			opID = a[3]
		}
		op, err := s.LinkOperation(context.Background(), a[1], action, kind, role, opID)
		if err != nil {
			return err
		}
		return output(op)
	case "peer-ssh-method":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("peer-ssh-method PEER [auto|agent|ssh:HOST_ID]")
		}
		var update *string
		if len(a) == 3 {
			update = &a[2]
		}
		method, err := s.PeerSSHMethod(context.Background(), a[1], update)
		if err != nil {
			return err
		}
		return output(map[string]string{"method": method})
	case "peer-ssh-access":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("peer-ssh-access PEER [allow|deny]")
		}
		action := ""
		if len(a) == 3 {
			action = a[2]
			if action != "allow" && action != "deny" {
				return errors.New("local approval must be allow or deny")
			}
		}
		var access storage.SSHAccess
		if action == "" {
			access, err = s.AgentSSHAccess(context.Background(), a[1], "")
		} else {
			access, err = s.SetAgentSSHAccess(context.Background(), a[1], action == "allow")
		}
		if err != nil {
			return err
		}
		return output(access)
	case "network-rule":
		features := netgw.Features()
		if len(a) < 3 || len(a) > 4 || !slices.Contains(features, a[2]) {
			return fmt.Errorf("network-rule PEER <%s> [allow|deny]", strings.Join(features, "|"))
		}
		peer, err := (&command{state: s}).peer(a[1])
		if err != nil {
			return err
		}
		ctx := context.Background()
		if len(a) == 4 {
			if a[3] != "allow" && a[3] != "deny" {
				return errors.New("network rule must be allow or deny")
			}
			if err := s.SetOutboundBlocked(ctx, peer.ID, a[2], a[3] == "deny"); err != nil {
				return err
			}
		}
		blocked, err := s.OutboundBlocked(ctx, peer.ID, a[2])
		if err != nil {
			return err
		}
		return output(map[string]any{"peer": peer.ID, "feature": a[2], "allowed": !blocked})
	case "network-policy":
		var update map[string]bool
		if len(a) == 2 && a[1] == "-" {
			dec := json.NewDecoder(io.LimitReader(os.Stdin, 8192))
			if err := dec.Decode(&update); err != nil {
				return err
			}
		} else if len(a) != 1 {
			return errors.New("network-policy [-]")
		}
		policy, err := s.NetworkPolicy(context.Background(), update)
		if err != nil {
			return err
		}
		return output(policy)
	case "acl":
		return aclCommand(s, a)
	case "server":
		return serverCmd(*state, s, a[1:])
	case "relay":
		return relayCommand(s, id, *state, a)
	case "tailnet-pair-match", "tailnet-pair":
		return tailnetPairCommand(s, id, *state, *controlSocket, *tailnetMode, *endpoint, a)
	case "peer-tags":
		return peerTagsCommand(s, a)
	case "access":
		return accessCommand(s, a)
	case "group":
		return groupCommand(s, a)
	case "desktop-access":
		return desktopAccessCommand(s, a)
	case "adb-devices":
		return output(discoverADBDevices(context.Background()))
	case "adb-forward-peer":
		if len(a) != 2 || runtime.GOOS != "linux" {
			return errors.New("adb-forward-peer PEER is only available on Linux USB hosts")
		}
		peer, e := s.Peer(a[1])
		if e != nil || peer.Status != "paired" {
			return storage.ErrDenied
		}
		adb := linkctl.FindADBPath()
		if adb == "" {
			return errors.New("adb binary not found on host")
		}
		ctx, stop := context.WithTimeout(context.Background(), 14*time.Second)
		defer stop()
		for _, device := range discoverADBDevices(ctx) {
			endpoint := device.Endpoint
			var addedPort string
			if endpoint == "" {
				raw, err := exec.CommandContext(ctx, adb, "-s", device.Serial, "forward", "tcp:0", "tcp:8731").Output()
				port, parseErr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 16)
				if err != nil || parseErr != nil || port == 0 {
					continue
				}
				addedPort = strconv.FormatUint(port, 10)
				endpoint = net.JoinHostPort("127.0.0.1", addedPort)
			}
			loopback, _ := direct.NewCIDR("lo", "127.0.0.1/8")
			attempt, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
			c := &command{state: s, identity: id, provider: loopback, ctx: attempt,
				endpoint: endpoint, selectedTransport: "adb"}
			cl, candidate, verifyErr := c.connect(peer.ID, true)
			cancel()
			if verifyErr == nil {
				cl.Close()
				return output(candidate)
			}
			if addedPort != "" {
				cleanup, stopCleanup := context.WithTimeout(context.Background(), 3*time.Second)
				_ = exec.CommandContext(cleanup, adb, "-s", device.Serial, "forward", "--remove", "tcp:"+addedPort).Run()
				stopCleanup()
			}
		}
		return errors.New("no wired USB Android device authenticated as this peer")
	case "adb-reverse":
		serial := ""
		if len(a) >= 2 {
			serial = a[1]
		}
		res, re := linkctl.Prepare(context.Background(), *state, protocol.ConnectionPrepareRequest{Kind: "adb_usb", Serial: serial}, nil)
		if re != nil {
			return re
		}
		return output(res)
	case "link-caps":
		caps := linkctl.DetectCapabilities(context.Background())
		caps.Battery = platform.Battery(*state)
		return output(caps)
	case "link-details":
		liIface := ""
		if len(a) >= 2 {
			liIface = a[1]
		}
		res := linkctl.WifiLinkDetails(context.Background(), liIface)
		if res == nil {
			return output(map[string]any{})
		}
		return output(res)
	case "link-active":
		return output(linkctl.ActiveDirectLink(context.Background(), *state))
	case "link-lease-watch":
		if len(a) != 2 {
			return errors.New("link-lease-watch OPERATION_ID")
		}
		return watchLocalLinkLease(context.Background(), s, *state, a[1])
	case "link-local-commit":
		if len(a) != 2 {
			return errors.New("link-local-commit OPERATION_ID")
		}
		if err := commitLocalLink(context.Background(), s, a[1]); err != nil {
			return err
		}
		return output(map[string]bool{"committed": true})
	case "link-host":
		if len(a) != 2 || a[1] != "-" {
			return errors.New("link-host -")
		}
		var req protocol.ConnectionPrepareRequest
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 8192)).Decode(&req); err != nil {
			return err
		}
		if req.Kind != "hotspot" && req.Kind != "wifi_direct" {
			return errors.New("invalid host link kind")
		}
		if err := startLocalLinkLease(context.Background(), s, *state, req.OperationID, req.LeaseSeconds); err != nil {
			return err
		}
		hostCtx, stop := context.WithTimeout(context.Background(), 45*time.Second)
		defer stop()
		res, err := linkctl.Prepare(hostCtx, *state, req, nil)
		if err != nil {
			return err
		}
		return output(res)
	case "wifi-join":
		var req protocol.ConnectionPrepareRequest
		if len(a) >= 2 && a[1] == "-" {
			rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 8192))
			if re != nil {
				return re
			}
			if re = json.Unmarshal(rawReq, &req); re != nil {
				return re
			}
		}
		req.Kind = "wifi_join"
		if err := startLocalLinkLease(context.Background(), s, *state, req.OperationID, req.LeaseSeconds); err != nil {
			return err
		}
		jctx, jcancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer jcancel()
		res, je := linkctl.JoinWifiNetwork(jctx, *state, protocol.ConnectionPrepareRequest{
			Kind:       "wifi_join",
			SSID:       req.SSID,
			Passphrase: req.Passphrase,
			BSSID:      req.BSSID,
			Band:       req.Band,
		}, nil)
		if je != nil {
			return je
		}
		return output(res)
	case "wifi-restore", "link-stop", "hotspot-stop":
		res, re := linkctl.Restore(context.Background(), *state)
		if re != nil {
			return re
		}
		if lease, err := s.LinkLease(context.Background()); err == nil && lease.Peer == "local" && res.OK {
			_, _ = s.ChangeLinkLease(context.Background(), "local", lease.ID, "restored", 0)
		}
		return output(res)
	case "peer-actions":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("peer-actions PEER_ID [-]")
		}
		var update []storage.PeerAction
		save := false
		if len(a) == 3 {
			if a[2] != "-" {
				return errors.New("peer-actions PEER_ID [-]")
			}
			rawActions, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
			if re != nil {
				return re
			}
			if re = json.Unmarshal(rawActions, &update); re != nil {
				return re
			}
			save = true
		}
		actions, ae := s.PeerActions(a[1], update, save)
		if ae != nil {
			return ae
		}
		return output(actions)
	case "peer-ssh":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("peer-ssh PEER_ID [-]")
		}
		var update *storage.PeerSSHProfile
		if len(a) == 3 {
			if a[2] != "-" {
				return errors.New("peer-ssh PEER_ID [-]")
			}
			rawProfile, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
			if re != nil {
				return re
			}
			var prof storage.PeerSSHProfile
			if re = json.Unmarshal(rawProfile, &prof); re != nil {
				return re
			}
			update = &prof
		}
		prof, pe := s.PeerSSH(a[1], update)
		if pe != nil {
			return pe
		}
		return output(prof)
	case "host-ssh":
		if len(a) < 2 || len(a) > 3 {
			return errors.New("host-ssh HOST [-]")
		}
		var update *storage.PeerSSHProfile
		if len(a) == 3 {
			if a[2] != "-" {
				return errors.New("host-ssh HOST [-]")
			}
			rawProfile, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
			if re != nil {
				return re
			}
			var prof storage.PeerSSHProfile
			if re = json.Unmarshal(rawProfile, &prof); re != nil {
				return re
			}
			update = &prof
		}
		prof, pe := s.HostSSH(a[1], update)
		if pe != nil {
			return pe
		}
		return output(prof)
	case "wireguard":
		if len(a) < 2 {
			return errors.New("wireguard status|import-conf|remove-conf|add-peer|probe")
		}
		switch a[1] {
		case "status":
			cfg, we := wireguard.LoadConfig(*state)
			if errors.Is(we, wireguard.ErrNotConfigured) {
				return output(map[string]any{
					"configured":      false,
					"backend":         wireguard.DetectBackend(*wgBackend),
					"public_key":      "",
					"local_tunnel_ip": "",
					"peers":           []wireguard.PeerConfig{},
				})
			}
			if we != nil {
				return we
			}
			return output(map[string]any{
				"configured":             true,
				"imported":               cfg.Imported,
				"default_route_stripped": cfg.DefaultRouteStripped,
				"scoped_allowed_ips":     cfg.ScopedAllowedIPs,
				"backend":                wireguard.DetectBackend(*wgBackend),
				"public_key":             cfg.PublicKey,
				"local_tunnel_ip":        cfg.LocalTunnelIP,
				"listen_port":            cfg.ListenPort,
				"peers":                  cfg.Peers,
			})
		case "import-conf":
			if len(a) != 3 || a[2] != "-" {
				return errors.New("wireguard import-conf - (reads .conf content from stdin)")
			}
			rawConf, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
			if re != nil {
				return re
			}
			cfg, we := wireguard.ImportConf(*state, string(rawConf))
			if we != nil {
				return we
			}
			return output(map[string]any{
				"configured":             true,
				"imported":               cfg.Imported,
				"default_route_stripped": cfg.DefaultRouteStripped,
				"scoped_allowed_ips":     cfg.ScopedAllowedIPs,
				"backend":                wireguard.DetectBackend(*wgBackend),
				"public_key":             cfg.PublicKey,
				"local_tunnel_ip":        cfg.LocalTunnelIP,
				"listen_port":            cfg.ListenPort,
				"peers":                  cfg.Peers,
			})
		case "remove-conf":
			if we := wireguard.DeleteConfig(*state); we != nil {
				return we
			}
			return output(map[string]any{"configured": false})
		case "init":
			return errors.New("WireGuard never auto-generates keys; import a .conf file with wireguard import-conf -")
		case "add-peer":
			if len(a) != 3 || a[2] != "-" {
				return errors.New("wireguard add-peer - (reads PeerConfig JSON from stdin)")
			}
			rawP, re := io.ReadAll(io.LimitReader(os.Stdin, 16384))
			if re != nil {
				return re
			}
			var peerCfg wireguard.PeerConfig
			if re = json.Unmarshal(rawP, &peerCfg); re != nil {
				return re
			}
			cfg, we := wireguard.UpsertPeer(*state, peerCfg)
			if we != nil {
				return we
			}
			return output(map[string]any{"status": "peer_saved", "peers": cfg.Peers})
		case "probe":
			if len(a) != 3 {
				return errors.New("wireguard probe TUNNEL_IP:PORT")
			}
			wp := &wireguard.Provider{
				StateDir:    *state,
				Control:     tailnetipc.Client{Socket: filepath.Join(*state, "wireguard", "control.sock")},
				BackendMode: *wgBackend,
			}
			cand, we := wp.Probe(context.Background(), transport.Candidate{Endpoint: a[2], Transport: wp.ID()})
			if we != nil {
				return we
			}
			return output(cand)
		default:
			return errors.New("unknown wireguard subcommand")
		}
	}
	var p *direct.Provider
	var lanErr error
	policy, policyErr := s.NetworkPolicy(context.Background(), nil)
	if policyErr != nil {
		return policyErr
	}
	if !networkAllowsTransport(policy, *transportID) {
		return errors.New("transport disabled in Network settings")
	}
	switch *transportID {
	case "lan":
		p, err = direct.NewCIDR(*iface, *cidr)
		if err != nil {
			// Pairing can still go through the inviter's relay (for example on mobile data).
			if a[0] != "pair" && a[0] != "finish" {
				return err
			}
			lanErr = err
			p, err = nil, nil
			break
		}
		p.Discovery = func(ctx context.Context) ([]transport.Candidate, error) { return discovery.Browse(ctx, p) }
	case "adb", "ssh":
		p, err = direct.NewCIDR("lo", "127.0.0.1/8")
		if err != nil {
			return err
		}
	case "tailnet", "wireguard", "relay":
	default:
		return errors.New("unsupported selected transport")
	}
	reg := &transport.Registry{}
	if p != nil {
		if err = reg.Register(p); err != nil {
			return err
		}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if a[0] == "resolve" {
		var stopProbe context.CancelFunc
		ctx, stopProbe = context.WithTimeout(ctx, 8*time.Second)
		defer stopProbe()
	}
	// Peers reached directly learn where this device's agent listens now.
	client.SetAnnounce(agentEndpoint(*state))
	c := &command{
		state: s, identity: id, provider: p, endpoint: *endpoint, ctx: ctx,
		selectedTransport: *transportID, stateDir: *state,
		ifaceName: *iface, cidrVal: *cidr, controlSocket: *controlSocket,
		tailnetMode: *tailnetMode, wgBackend: *wgBackend, wgTunnelOnly: *wgTunnelOnly,
	}
	if *transportID == "tailnet" {
		c.overlay, err = openOverlay(ctx, *state, *controlSocket, *tailnetMode)
		if err != nil {
			return err
		}
		if err = reg.Register(c.overlay); err != nil {
			return err
		}
	} else if *transportID == "relay" && a[0] != "pair" {
		rp, ok := relayProvider(s, id)
		if !ok {
			return errors.New("covey-relay is not set up on this device")
		}
		c.overlay, c.endpoint = rp, relay.EndpointHost
		if err = reg.Register(c.overlay); err != nil {
			return err
		}
	} else if *transportID == "wireguard" {
		c.overlay = &wireguard.Provider{
			StateDir:    *state,
			Control:     tailnetipc.Client{Socket: filepath.Join(*state, "wireguard", "control.sock")},
			BackendMode: *wgBackend,
			TunnelOnly:  *wgTunnelOnly,
		}
		if err = reg.Register(c.overlay); err != nil {
			return err
		}
	}
	if a[0] == "discover" {
		if p == nil {
			return errors.New("LAN discovery requires a selected local network")
		}
		all, e := p.DiscoverCandidates(ctx)
		if e != nil {
			return e
		}
		return output(all)
	}
	if a[0] == "pair" {
		if len(a) != 2 {
			return errors.New("pair INVITATION_FILE (or - for stdin)")
		}
		var data []byte
		if a[1] == "-" {
			data, err = io.ReadAll(io.LimitReader(os.Stdin, 4096))
		} else {
			data, err = os.ReadFile(a[1])
		}
		if err != nil {
			return err
		}
		inv, err := protocol.ParseInvitation(data)
		if err != nil {
			return err
		}
		if *transportID == "tailnet" && c.endpoint == "" {
			c.endpoint = inv.TailnetEndpoint
		}
		var status protocol.PairStatus
		if *transportID == "relay" {
			pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
			defer pcancel()
			if status, err = pairViaRelay(pctx, s, id, inv); err != nil {
				return err
			}
			return output(map[string]any{"id": status.ID, "status": status.Status, "name": status.Name, "route": "relay"})
		}
		if lanErr != nil {
			if inv.Relay == nil {
				return lanErr
			}
			pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
			defer pcancel()
			rs, rerr := pairViaRelay(pctx, s, id, inv)
			if rerr != nil {
				return fmt.Errorf("%w; relay: %v", lanErr, rerr)
			}
			return output(map[string]any{"id": rs.ID, "status": rs.Status, "name": rs.Name, "route": "relay"})
		}
		err = c.withPairingRoute(inv.ID, inv.LANEndpoint, func(ctx context.Context, cl *client.Client, v transport.Candidate) error {
			var e error
			status, e = cl.RequestPair(ctx, inv, id.Name)
			if e != nil {
				return e
			}
			return s.RecordPairingEndpoint(inv.ID, *transportID, v.Endpoint)
		})
		if err != nil && inv.Relay != nil {
			// No direct route to the inviter: try its relays with the invitation's join pass.
			pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
			defer pcancel()
			rs, rerr := pairViaRelay(pctx, s, id, inv)
			if rerr != nil {
				return fmt.Errorf("%w; relay: %v", err, rerr)
			}
			return output(map[string]any{"id": rs.ID, "status": rs.Status, "name": rs.Name, "route": "relay"})
		}
		if err != nil {
			return err
		}
		if inv.Relay != nil {
			_ = joinRelays(ctx, s, inv.Relay)
		}
		return output(status)
	}
	if len(a) < 2 {
		return errors.New("device name or full id required")
	}
	peer, err := c.peer(a[1])
	if err != nil {
		return err
	}
	if c.endpoint == "" && (*transportID == "adb" || *transportID == "ssh" || *transportID == "wireguard" || *transportID == "tailnet") {
		if savedConn, ce := s.Connection(peer.ID, nil); ce == nil {
			if *transportID == "adb" && savedConn.AdbEndpoint != "" {
				c.endpoint = savedConn.AdbEndpoint
			} else if *transportID == "ssh" && savedConn.SshEndpoint != "" {
				c.endpoint = savedConn.SshEndpoint
			} else if *transportID == "wireguard" && savedConn.WireGuardEndpoint != "" {
				c.endpoint = savedConn.WireGuardEndpoint
			} else if *transportID == "tailnet" && savedConn.TailnetEndpoint != "" {
				c.endpoint = savedConn.TailnetEndpoint
			} else if savedConn.Transport == *transportID && savedConn.Endpoint != "" {
				c.endpoint = savedConn.Endpoint
			}
		}
	}

	if run := peerCommands[a[0]]; run != nil {
		return run(ctx, g, c, peer.ID, a)
	}
	if a[0] == "finish" {
		conn, err := s.Connection(peer.ID, nil)
		if err != nil {
			return err
		}
		err = lanErr
		if lanErr == nil && (c.overlay == nil || *transportID != "relay") {
			err = c.withPairingRoute(peer.ID, conn.LanEndpoint, func(ctx context.Context, cl *client.Client, v transport.Candidate) error {
				if err := cl.FinishPair(ctx); err != nil {
					return err
				}
				return s.RecordVerifiedEndpoint(peer.ID, *transportID, v.Endpoint)
			})
		}
		if err != nil || *transportID == "relay" {
			// A device paired through the owner's relay finishes there when no direct route works.
			if rp, ok := relayProvider(s, id); ok {
				if cfg, _ := s.RelaySettings(ctx); cfg.IsOwner(peer.ID) {
					rcl := client.New(id, s, rp, transport.Candidate{DeviceID: peer.ID, Endpoint: relay.EndpointHost, Transport: relay.ID})
					fctx, fcancel := context.WithTimeout(ctx, 30*time.Second)
					rerr := rcl.FinishPair(fctx)
					fcancel()
					rcl.Close()
					if rerr == nil {
						return output(map[string]string{"status": "paired", "id": peer.ID, "route": "relay"})
					}
					if err == nil {
						err = rerr
					} else {
						err = fmt.Errorf("%w; relay: %v", err, rerr)
					}
				}
			}
		}
		if err != nil {
			return err
		}
		return output(map[string]string{"status": "paired", "id": peer.ID})
	}
	switch a[0] {
	case "roots", "list", "stat", "preview", "terminal-files", "send-file", "send-folder", "speedtest", "update-offer", "update-pull", "packages-offered", "packages-pull":
		c.wakeFallback = true
	}
	cl, candidate, err := c.connect(peer.ID, true)
	if err != nil {
		return err
	}
	defer cl.Close()
	if run := remoteCommands[a[0]]; run != nil {
		return run(ctx, c, cl, candidate, a)
	}
	switch a[0] {
	case "resolve":
		handshake := time.Now().UTC()
		s.RecordHandshake(peer.ID, handshake)
		if c.verifiedDevice.ID == peer.ID {
			_ = s.RecordPeerSSHName(peer.ID, c.verifiedDevice.SSHName)
			recordPeerSSHHostKey(s, c.stateDir, peer.ID, c.verifiedDevice.SSHHostKey)
		}
		switch *transportID {
		case "lan":
			if !*manualLANContext && !isManualLAN(candidate.Interface) {
				_ = s.RecordVerifiedEndpoint(peer.ID, "lan", candidate.Endpoint)
			}
		case "tailnet":
			_ = s.RecordVerifiedEndpoint(peer.ID, "tailnet", candidate.Endpoint)
		case "wireguard":
			if candidate.PathKind != "direct-lan" {
				_ = s.RecordVerifiedEndpoint(peer.ID, "wireguard", candidate.Endpoint)
			}
		}
		if conn, e := s.Connection(peer.ID, nil); e == nil && conn.LastMiBPerSecond > 0 {
			candidate.MiBPerSecond = conn.LastMiBPerSecond
			candidate.BytesPerSecond = conn.LastMiBPerSecond * 1024 * 1024
		}
		// An approved device that paired outside a relay invitation learns the relays here.
		if joined, _ := offerRelays(ctx, s, id, cl, c.verifiedDevice, false); joined == "joined" && c.verifiedDevice.Capabilities != nil {
			c.verifiedDevice.Capabilities.RelayFleet = id.ID
		}
		return output(struct {
			transport.Candidate
			Capabilities    *protocol.DeviceCapabilities `json:"capabilities,omitempty"`
			Software        *protocol.Software           `json:"software,omitempty"`
			Features        []string                     `json:"features,omitempty"`
			DesktopReason   string                       `json:"desktop_unavailable,omitempty"`
			LastHandshakeAt int64                        `json:"last_handshake_at"`
		}{candidate, c.verifiedDevice.Capabilities, c.verifiedDevice.Software, c.verifiedDevice.Features, c.verifiedDevice.DesktopUnavailable, handshake.Unix()})
	case "peer-caps":
		dev := c.verifiedDevice
		return output(map[string]any{
			"id":                  dev.ID,
			"name":                dev.Name,
			"features":            dev.Features,
			"desktop_unavailable": dev.DesktopUnavailable,
			"capabilities":        dev.Capabilities,
			"software":            dev.Software,
			"rtt":                 candidate.RTT,
			"endpoint":            candidate.Endpoint,
			"transport":           candidate.Transport,
		})
	case "introduce":
		return introduceCommand(ctx, s, cl, a)
	case "relay-offer":
		status, err := offerRelays(ctx, s, id, cl, c.verifiedDevice, true)
		if err != nil {
			return err
		}
		if status == "" {
			return errors.New("relays are offered only by their owner, to a device approved for them that supports offers")
		}
		return output(map[string]string{"status": status, "id": peer.ID})
	case "server-addons":
		return serverAddonsCommand(ctx, cl, a)
	case "commit-link":
		if len(a) != 3 {
			return errors.New("commit-link PEER OPERATION_ID")
		}
		cl, _, err := c.connect(a[1], true)
		if err != nil {
			return err
		}
		defer cl.Close()
		var result map[string]any
		if err = cl.PostJSON(c.ctx, "/v1/connections/commit", map[string]string{"operation_id": a[2]}, &result); err != nil {
			return err
		}
		return output(result)
	case "prepare-link":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("prepare-link PEER -")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 8192))
		if re != nil {
			return re
		}
		var req protocol.ConnectionPrepareRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		var res protocol.ConnectionPrepareResult
		if err = cl.PostJSON(ctx, "/v1/connections/prepare", req, &res); err != nil {
			return err
		}
		return output(res)
	case "restore-link":
		var res protocol.ConnectionPrepareResult
		if err = cl.PostJSON(ctx, "/v1/connections/restore", map[string]any{}, &res); err != nil {
			return err
		}
		return output(res)
	case "update-offer":
		// update-offer PEER VERSION CODE tells the peer that this device has
		// a newer app; its owner decides whether to install it.
		if len(a) != 4 {
			return errors.New("update-offer PEER VERSION CODE")
		}
		code, perr := strconv.ParseInt(a[3], 10, 64)
		if perr != nil || code <= 0 {
			return errors.New("invalid version code")
		}
		var reply map[string]bool
		if err = cl.PostJSON(ctx, protocol.UpdateOfferPath, map[string]any{"app": a[2], "app_code": code}, &reply); err != nil {
			return err
		}
		return output(reply)
	case "update-pull":
		// update-pull PEER DIR downloads the peer's APK and verifies it on
		// disk after writing.
		if len(a) != 3 || !filepath.IsAbs(a[2]) {
			return errors.New("update-pull PEER ABSOLUTE_DIR")
		}
		return pullUpdatePackage(ctx, cl, a[2])
	case "packages-offered", "packages-pull":
		return peerPackages(ctx, cl, *state, a)
	case "speedtest":
		secs := 5
		if len(a) >= 3 {
			if v, pe := strconv.Atoi(a[2]); pe == nil && v >= 1 && v <= 15 {
				secs = v
			}
		}
		st, se := cl.SpeedTest(ctx, secs)
		if se != nil {
			return se
		}
		if conn, ce := s.Connection(peer.ID, nil); ce == nil {
			conn.LastMiBPerSecond = st.MiBPerSecond
			_, _ = s.Connection(peer.ID, &conn)
		}
		return output(map[string]any{
			"bytes":          st.Bytes,
			"mib":            st.MiB,
			"seconds":        st.Seconds,
			"mib_per_second": st.MiBPerSecond,
			"transport":      candidate.Transport,
			"endpoint":       candidate.Endpoint,
		})
	default:
		return errors.New("unknown command")
	}
}

type adbDeviceInfo struct {
	Serial   string `json:"serial"`
	Kind     string `json:"kind"`  // "usb" | "wireless"
	Label    string `json:"label"` // "ADB over USB" | "Wireless ADB"
	Endpoint string `json:"endpoint"`
	Model    string `json:"model,omitempty"`
}

func discoverADBDevices(ctx context.Context) []adbDeviceInfo {
	devices := []adbDeviceInfo{}
	adbPath := linkctl.FindADBPath()
	if adbPath == "" {
		return devices
	}
	dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(dctx, adbPath, "devices", "-l").Output()
	if err != nil {
		return devices
	}
	wired := linkctl.USBADBSerials(string(out))
	if len(wired) == 0 {
		return devices
	}
	fwdOut, _ := exec.CommandContext(dctx, adbPath, "forward", "--list").Output()
	existingFwd := map[string]string{}
	for _, line := range strings.Split(string(fwdOut), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == "tcp:8731" && strings.HasPrefix(fields[1], "tcp:") {
			if port, err := strconv.ParseUint(strings.TrimPrefix(fields[1], "tcp:"), 10, 16); err == nil && port > 0 {
				existingFwd[fields[0]] = net.JoinHostPort("127.0.0.1", strconv.FormatUint(port, 10))
			}
		}
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "device" || !slices.Contains(wired, fields[0]) {
			continue
		}
		forward := adbDeviceInfo{Serial: fields[0], Kind: "usb", Label: "ADB over USB", Endpoint: existingFwd[fields[0]]}
		for _, field := range fields[2:] {
			if model, ok := strings.CutPrefix(field, "model:"); ok {
				forward.Model = model
				break
			}
		}
		devices = append(devices, forward)
	}
	return devices
}

func tailnetResolveIP(st tailnetipc.Response, target string) string {
	want := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(target), "."))
	if want == "" {
		return ""
	}
	pickIP := func(ips []string) string {
		for _, ip := range ips {
			if parsed := net.ParseIP(strings.TrimSpace(ip)); parsed != nil && parsed.To4() != nil {
				return parsed.String()
			}
		}
		if len(ips) > 0 {
			return strings.TrimSpace(ips[0])
		}
		return ""
	}
	if st.Hostname != "" && strings.EqualFold(strings.TrimSpace(st.Hostname), want) {
		if ip := pickIP(st.IPs); ip != "" {
			return ip
		}
	}
	for _, selfIP := range st.IPs {
		if strings.EqualFold(strings.TrimSpace(selfIP), want) {
			return strings.TrimSpace(selfIP)
		}
	}
	for _, peer := range st.Peers {
		if strings.EqualFold(strings.TrimSpace(peer.Name), want) {
			return pickIP(peer.IPs)
		}
		dnsFull := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(peer.DNSName), "."))
		if dnsFull != "" {
			dnsShort := strings.Split(dnsFull, ".")[0]
			if want == dnsFull || want == dnsShort {
				return pickIP(peer.IPs)
			}
		}
		for _, ip := range peer.IPs {
			if strings.EqualFold(strings.TrimSpace(ip), want) {
				return strings.TrimSpace(ip)
			}
		}
	}
	return ""
}

func tailnetHostMatches(st tailnetipc.Response, target string) bool {
	return tailnetResolveIP(st, target) != ""
}

// privilegedHelper runs the Remote desktop add-on's helper roles; nil without it.
var privilegedHelper func(args []string) (bool, error)

func main() {
	// Privileged helpers (started by the agent itself through sudo) run
	// before flag parsing and never start the agent.
	if privilegedHelper != nil {
		if handled, err := privilegedHelper(os.Args[1:]); handled {
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		agentMain(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "agent-program" {
		if err := agentProgram(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "push-gateway" {
		pushGatewayMain(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "relay-serve" {
		relayServeMain(os.Args[2:])
		return
	}
	// Installs from before the rename start the agent as bridge-agent.
	if base := filepath.Base(os.Args[0]); strings.HasPrefix(base, "bridge-agent") || strings.HasPrefix(base, "libbridge_agent") {
		agentMain(os.Args[1:])
		return
	}
	if err := run(); err != nil {
		_ = json.NewEncoder(os.Stderr).Encode(protocol.Error{Code: "command_failed", Message: err.Error()})
		os.Exit(1)
	}
}

func pullUpdatePackage(ctx context.Context, cl *client.Client, dir string) error {
	res, err := cl.OpenUpdatePackage(ctx)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	want := strings.ToLower(res.Header.Get("X-Covey-XXH64"))
	if len(want) != 16 || res.ContentLength <= 0 || res.ContentLength > 1<<30 {
		return errors.New("the device sent no verifiable package")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	out, err := os.CreateTemp(dir, "covey-update-*.apk")
	if err != nil {
		return err
	}
	path := out.Name()
	keep := false
	defer func() {
		if !keep {
			os.Remove(path)
		}
	}()
	n, err := io.Copy(out, io.LimitReader(res.Body, res.ContentLength+1))
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != res.ContentLength {
		return errors.New("the package download was incomplete")
	}
	// Verify the stored bytes, not the stream.
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	h := xxhash.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return err
	}
	if got := fmt.Sprintf("%016x", h.Sum64()); got != want {
		return fmt.Errorf("package XXH64 mismatch: %s, expected %s", got, want)
	}
	keep = true
	code, _ := strconv.ParseInt(res.Header.Get("X-Covey-App-Code"), 10, 64)
	return output(map[string]any{
		"path": path, "xxh64": want, "size": n,
		"app": res.Header.Get("X-Covey-App-Version"), "app_code": code,
	})
}
