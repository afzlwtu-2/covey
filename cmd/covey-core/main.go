// The covey-core command line: run parses the global flags, opens the state and dispatches each subcommand, reaching paired devices over the selected transport.
package main

import (
	"bufio"
	"context"
	"covey/internal/actions"
	"covey/internal/auth"
	"covey/internal/bootstrap"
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
	"covey/internal/remotedesk"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/sysstats"
	"covey/internal/tailnetipc"
	"covey/internal/transfer"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/internal/transport/relay"
	"covey/internal/transport/tailnet"
	"covey/internal/transport/tailscaled"
	"covey/internal/transport/wireguard"
	"covey/protocol"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/cespare/xxhash/v2"
	"io"
	"net"
	"net/url"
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
	if *state == "" || len(a) == 0 {
		return errors.New("usage: covey-core --state DIR [--interface wlan0 --lan-cidr LOCAL/24] init|identity|export|invite|peers|approve|revoke|discover|pair|finish|roots|list|stat|pull|resolve")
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

	if a[0] == "ensure-termux-ssh" {
		exe, _ := os.Executable()
		var enableSSHD *bool
		for _, arg := range a[1:] {
			switch arg {
			case "--openssh=true":
				v := true
				enableSSHD = &v
			case "--openssh=false":
				v := false
				enableSSHD = &v
			}
		}
		if err := bootstrap.EnsureTermuxSSHWithMode(*state, exe, enableSSHD, *iface, *cidr); err != nil {
			return err
		}
		return output(map[string]bool{"ok": true})
	}

	if a[0] == "termux-setup" {
		setup := flag.NewFlagSet("termux-setup", flag.ContinueOnError)
		mode := setup.String("mode", "base", "base, tools, ssh-client, openssh, or adb")
		archive := setup.String("archive", "", "verified upstream release archive")
		digest := setup.String("release-sha256", "", "published upstream archive digest")
		if err := setup.Parse(a[1:]); err != nil {
			return err
		}
		if setup.NArg() != 0 {
			return errors.New("unexpected Termux setup argument")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
		defer cancel()
		exe, _ := os.Executable()
		return bootstrap.SetupTermuxEnvironment(ctx, *state, exe, *mode, *archive, *digest, func(line string) {
			fmt.Println(line)
		})
	}

	if len(a) >= 2 && a[0] == "termux-backup" {
		switch a[1] {
		case "list":
			fs := flag.NewFlagSet("termux-backup list", flag.ContinueOnError)
			subpath := fs.String("path", "", "relative path inside Termux Home")
			if err := fs.Parse(a[2:]); err != nil {
				return err
			}
			entries, err := bootstrap.ListTermuxBackupEntries(*state, *subpath)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"entries":          entries,
				"default_excludes": bootstrap.DefaultTermuxBackupExcludes,
			})
		case "create":
			fs := flag.NewFlagSet("termux-backup create", flag.ContinueOnError)
			specJSON := fs.String("spec", "", "optional JSON TermuxBackupOptions")
			if err := fs.Parse(a[2:]); err != nil {
				return err
			}
			var opts bootstrap.TermuxBackupOptions
			if strings.TrimSpace(*specJSON) != "" {
				if err := json.Unmarshal([]byte(*specJSON), &opts); err != nil {
					return fmt.Errorf("invalid backup spec: %w", err)
				}
			}
			report, err := bootstrap.WriteTermuxBackupWithOptions(*state, os.Stdout, opts)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stderr).Encode(report)
		case "restore":
			info, err := bootstrap.RestoreTermuxBackup(*state, os.Stdin)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(info)
		}
		return errors.New("termux-backup list|create|restore")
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

	if a[0] == "local-terminal-detached" {
		return detachedTerminalCommand(*state, a[1:])
	}
	if a[0] == "network-process" {
		return networkProcessCommand(*state, a[1:])
	}

	if a[0] == "app-update" {
		return appUpdateCommand(*state, a)
	}
	if a[0] == "tray" {
		return trayCommand(*state, a[1:])
	}
	if a[0] == "agent-service" {
		return agentServiceCommand(a[1:])
	}
	if a[0] == "linux-integrate" {
		return linuxIntegrateCommand(*state, a[1:])
	}
	if a[0] == "app-cache" {
		return appCacheCommand(*state, a[1:], os.Stdin)
	}
	if a[0] == "terminal-open" {
		// terminal-open - : {"remote": {...}, "emulator": "alacritty -e"} on stdin.
		var request bootstrap.ExternalTerminalRequest
		if len(a) != 2 || a[1] != "-" {
			return errors.New("terminal-open - (reads a JSON request from stdin)")
		}
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&request); err != nil {
			return errors.New("invalid terminal-open request")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := bootstrap.OpenExternalTerminal(ctx, *state, request)
		if err != nil {
			return err
		}
		return output(result)
	}
	if runtime.GOOS == "android" && (len(a) == 3 || len(a) == 4) && a[0] == "terminal-workspace" && a[1] == "open" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		client := ""
		if len(a) == 4 {
			client = a[3]
		}
		return bootstrap.OpenAndroidTerminalDirectory(ctx, *state, a[2], client)
	}

	if a[0] == "netstats" {
		return netstatsCommand(*state, a[1:])
	}
	if a[0] == "metered" {
		return meteredCommand(*state, a[1:])
	}
	if a[0] == "chat" {
		// Talks to the running agent over its private socket; no store access.
		return chatCommand(*state, a, os.Stdin)
	}
	if a[0] == "operator" {
		// Run by an agent in a Covey chat: the device operating the chat.
		return operatorCommand(*state, a[1:], os.Stdin)
	}
	if a[0] == "agents" && agentsOpensPicker(a[1:]) {
		// On a terminal, `covey agents` is the chat list that opens agents' own CLIs.
		return aiCommand(*state, a[1:])
	}
	if a[0] == "stuck" {
		// Run by Claude Code as a hook in a terminal, or by the owner for the report.
		return stuckCommand(*state, a[1:], os.Stdin, os.Stdout)
	}
	if a[0] == "statusline" {
		// Run by Claude Code, Qwen Code and Antigravity in a terminal for their status line.
		return statuslineCommand(*state, a[1:])
	}
	if a[0] == "ai" {
		// Starts an agent's own CLI on this terminal, through the running agent.
		return aiCommand(*state, a[1:])
	}
	if a[0] == "hub" {
		// The Agent Hub migration (~/.afzl-covey) and the agents' rules links on this device.
		return hubCommand(a[1:])
	}
	if a[0] == "browser-endpoint" || a[0] == "browser-stop" || a[0] == "browser-profiles" || a[0] == "browser-sync" {
		// The browser an agent drives on this device (`covey mcp` reaches it over agent SSH).
		return browserCommand(*state, a)
	}
	if a[0] == "mcp" && len(a) > 1 && a[1] == "config" {
		return mcpConfigCommand()
	}
	if a[0] == "mode" {
		// The agents' interaction mode on this device (replaces ~/.agent-mode).
		return modeCommand(*state, a[1:])
	}
	if a[0] == "secret" {
		// The Agent Hub's credentials, through the running agent; no store access.
		return secretCommand(*state, a[1:], os.Stdin)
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
	if a[0] == "notify" {
		// Hooks run this on every agent turn; it only touches files under STATE/alerts.
		return notifyCommand(*state, a)
	}
	if a[0] == "app-backup" {
		// Runs before the store opens, so a restore never replaces a
		// database this process holds.
		return appBackupCommand(*state, a)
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
	switch a[0] {
	case "mcp":
		// An MCP server on stdio for the coding agent that started it.
		return mcpMain(s, *state, id, func() (string, string) {
			if savedIface, savedCIDR := savedLANContext(*state); savedIface != "" {
				return savedIface, savedCIDR
			}
			return agentLANContext(*state)
		})
	case "monitor":
		return output(sysstats.New(*state).Get(context.Background(), sysstats.All))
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
	case "dev":
		return devCommand(s, *state, a, os.Stdin, func() alertPeerDialer {
			if savedIface, savedCIDR := savedLANContext(*state); !explicitRouteFlag("interface") && savedIface != "" {
				*iface, *cidr = savedIface, savedCIDR
			}
			transport := ""
			if explicitRouteFlag("transport") {
				transport = *transportID
			}
			return newPeerDialer(s, id, *state, func() (string, string) { return *iface, *cidr }, transport, *endpoint)
		})
	case "agents", "ring":
		if !explicitRouteFlag("interface") && !explicitRouteFlag("lan-cidr") {
			// From a notification button nobody passes the link: use the app's saved one, else
			// the one the running agent listens on.
			if savedIface, savedCIDR := savedLANContext(*state); savedIface != "" {
				*iface, *cidr = savedIface, savedCIDR
			} else if agentIface, agentCIDR := agentLANContext(*state); agentIface != "" {
				*iface, *cidr = agentIface, agentCIDR
			}
		}
		transport := ""
		if explicitRouteFlag("transport") {
			transport = *transportID
		}
		dial := newPeerDialer(s, id, *state, func() (string, string) { return *iface, *cidr }, transport, *endpoint)
		if a[0] == "ring" {
			return ringCommand(s, *state, a, dial)
		}
		return agentsCommand(s, *state, a, os.Stdin, dial)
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
	case "peer-maintain":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("peer-maintain PEER - (reads a JSON request from stdin)")
		}
		// Like agent-ssh-proxy: without route flags, race every allowed route.
		explicit := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["transport"] {
			*transportID = ""
		}
		if !explicit["interface"] && !explicit["lan-cidr"] {
			if savedIface, savedCIDR := savedLANContext(*state); savedIface != "" {
				*iface, *cidr = savedIface, savedCIDR
			}
		}
		return peerMaintainCommand(s, id, a[1], os.Stdin, func(ctx context.Context, peerID string) (net.Conn, string, error) {
			return dialAgentSSHStream(ctx, s, id, peerID, *state, *iface, *cidr, *controlSocket, *tailnetMode, *wgBackend, *wgTunnelOnly, *transportID, *endpoint)
		})
	case "agent-ssh-proxy":
		if len(a) != 2 {
			return errors.New("agent-ssh-proxy PEER")
		}
		peer, ok := matchAgentSSHPeer(s, a[1])
		if !ok {
			if p2, pErr := s.Peer(a[1]); pErr == nil && p2.Status == "paired" {
				peer = p2
				ok = true
			}
		}
		if !ok {
			return errors.New("paired peer not found for Covey agent SSH")
		}
		// From ssh_config (ssh NAME) no route flags are passed: race every allowed route
		// (direct LAN on the current network, then covey-relay) instead of the CLI's LAN default.
		explicit := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["transport"] {
			*transportID = ""
		}
		if !explicit["interface"] && !explicit["lan-cidr"] {
			if savedIface, savedCIDR := savedLANContext(*state); savedIface != "" {
				*iface, *cidr = savedIface, savedCIDR
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		conn, ep, err := dialAgentSSHStream(
			ctx, s, id, peer.ID,
			*state, *iface, *cidr, *controlSocket, *tailnetMode, *wgBackend, *wgTunnelOnly,
			*transportID, *endpoint,
		)
		if err != nil {
			return err
		}
		defer conn.Close()
		if ep == relay.EndpointHost && *followDirect {
			// A tmux workspace survives a reconnect: once a direct route answers, end the
			// relay stream so the terminal's reconnect loop comes back over it.
			lanIface, lanCIDR := *iface, *cidr
			go func() {
				if waitForDirect(ctx, s, id, peer.ID, *state, func() (string, string) {
					return currentLAN(*state, lanIface, lanCIDR)
				}, nil) {
					fmt.Fprint(os.Stderr, "\r\nCovey: a direct link is available. Moving off the relay...\r\n")
					_ = conn.Close()
				}
			}()
		}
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
		// ssh learns the stream ended from our stdout, not from its next keepalive.
		_ = os.Stdout.Close()
		<-done
		return nil
	case "port-forward":
		if len(a) != 3 {
			return errors.New("port-forward PEER PORT")
		}
		peer, ok := matchAgentSSHPeer(s, a[1])
		if !ok {
			if p2, pErr := s.Peer(a[1]); pErr == nil && p2.Status == "paired" {
				peer = p2
				ok = true
			}
		}
		if !ok {
			return errors.New("paired peer not found for port forwarding")
		}
		// Race every allowed route, as agent-ssh-proxy does.
		explicit := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["transport"] {
			*transportID = ""
		}
		if !explicit["interface"] && !explicit["lan-cidr"] {
			if savedIface, savedCIDR := savedLANContext(*state); savedIface != "" {
				*iface, *cidr = savedIface, savedCIDR
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return portForwardCommand(ctx, func(ctx context.Context) (net.Conn, error) {
			conn, _, err := dialAgentSSHStream(ctx, s, id, peer.ID, *state, *iface, *cidr, *controlSocket,
				*tailnetMode, *wgBackend, *wgTunnelOnly, *transportID, *endpoint)
			return conn, err
		}, a[2], os.Stdin, os.Stdout)
	case "agent-terminal":
		if len(a) != 2 || a[1] != "-" {
			return errors.New("agent-terminal - (reads JSON session request followed by terminal frames)")
		}
		frames := bufio.NewScanner(os.Stdin)
		frames.Buffer(make([]byte, 4096), 64<<10)
		var req agentTerminalRequest
		if !frames.Scan() || json.Unmarshal(frames.Bytes(), &req) != nil {
			return errors.New("invalid agent terminal session request")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runAgentTerminalSession(
			ctx, s, id,
			*state, *iface, *cidr, *controlSocket, *tailnetMode, *wgBackend, *wgTunnelOnly,
			req, frames,
		)
	case "agent-ssh-run":
		if len(a) != 2 || a[1] != "-" {
			return errors.New("agent-ssh-run - (reads JSON request from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req agentSSHRunRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		res, ce := runAgentSSHCommand(
			sigCtx, s, id,
			*state, *iface, *cidr, *controlSocket, *tailnetMode, *wgBackend, *wgTunnelOnly,
			req, func(stream, chunk string) {
				evt, _ := json.Marshal(map[string]any{
					"ssh_output": true,
					"stream":     stream,
					"chunk":      chunk,
				})
				fmt.Fprintln(os.Stderr, string(evt))
			},
		)
		if ce != nil {
			return ce
		}
		return output(res)
	case "public-share":
		return publicShareCommand(*state, a)
	case "update-offers":
		// Newer app versions that paired devices offered to this device.
		if len(a) == 3 && a[1] == "dismiss" {
			return outputOr(server.EditUpdateOffers(*state, func(offers []server.UpdateOffer) []server.UpdateOffer {
				return slices.DeleteFunc(offers, func(o server.UpdateOffer) bool { return o.PeerID == a[2] })
			}), true)
		}
		return output(server.ReadUpdateOffers(*state))
	case "vault":
		return vaultCommand(*state, a)
	case "media-serve":
		return mediaServeCommand(*state)
	case "archive":
		return archiveCommand(a)
	case "fs":
		return fsCommand(a)
	case "local-files":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return localFiles(ctx, *state, a)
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
	case "gpu-access":
		return gpuAccessCommand(*state, a[1:])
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
	case "share-inbox":
		inbox, e := s.TextInbox()
		if e != nil {
			return e
		}
		return output(inbox)
	case "share-files":
		inbox, e := transfer.ListSharedFileInbox(*state)
		if e != nil {
			return e
		}
		return output(inbox)
	case "syncthing":
		return runSyncthing(a[1:], *state, *iface, *cidr, *syncApproved)
	case "project":
		return runProject(a[1:], *state, s, id, *iface, *cidr, *endpoint, *syncApproved)
	case "sync-local":
		return localSyncControl(*state, s, a, *syncApproved)
	case "sync-worker":
		return delegatedSyncControl(*state, s, a)
	case "sync-owner-stop":
		return stopOwnedSync(*state, s, a)
	case "sync-pairs":
		return localSyncPairs(s, a)
	case "action-inbox", "action-approve", "action-revoke":
		return localAction(s, a)
	case "terminal-workspace":
		if runtime.GOOS != "android" || len(a) != 2 || (a[1] != "running" && a[1] != "stop") {
			return errors.New("terminal-workspace running|stop")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return bootstrap.ManageAndroidTerminalWorkspace(ctx, *state, a[1] == "stop")
	case "ssh-tab":
		if len(a) != 2 {
			return errors.New("ssh-tab SOCKET")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		opts, err := sshOptions(ctx, s, bootstrap.TailnetOptions{StateDir: *state, ControlSocket: *controlSocket, Mode: *tailnetMode})
		if err != nil {
			return err
		}
		return bootstrap.RunSSHTab(ctx, opts, s, a[1])
	case "guest-open", "guest-list", "guest-pull", "guest-close", "guest-terminal",
		"guest-terminal-approve", "guest-terminal-revoke", "local-terminal":
		policy, pe := s.NetworkPolicy(context.Background(), nil)
		if pe != nil {
			return pe
		}
		return guestCommand(s, bootstrap.TailnetOptions{
			StateDir: *state, ControlSocket: *controlSocket, Mode: *tailnetMode, NetworkPolicy: policy,
		}, a)
	case "share-forget-text":
		if len(a) != 3 {
			return errors.New("share-forget-text SENDER_ID MESSAGE_ID")
		}
		if err = s.ForgetText(a[1], a[2]); err != nil {
			return err
		}
		return output(map[string]string{"status": "removed"})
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
	case "ssh-hosts":
		return sshHostsCommand(s, bootstrap.TailnetOptions{StateDir: *state, ControlSocket: *controlSocket, Mode: *tailnetMode}, a)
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
	case "desktop":
		return desktopCommand(s, id, desktopDialArgs{
			state: *state, iface: *iface, cidr: *cidr, controlSocket: *controlSocket, tailnetMode: *tailnetMode,
			wgBackend: *wgBackend, wgTunnelOnly: *wgTunnelOnly, transport: *transportID, endpoint: *endpoint,
		}, a)
	case "ssh-probe":
		var pos []string
		probeTransport := ""
		for i := 1; i < len(a); i++ {
			switch a[i] {
			case "--transport":
				if i+1 >= len(a) {
					return errors.New("missing value for --transport")
				}
				i++
				probeTransport = a[i]
			case "--remote-approved": // ignored; older apps pass it
			default:
				pos = append(pos, a[i])
			}
		}
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("ssh-probe HOST [PORT]")
		}
		port := 22
		if len(pos) == 2 {
			_, _ = fmt.Sscan(pos[1], &port)
		}
		opts, pe := sshOptions(context.Background(), s, bootstrap.TailnetOptions{
			SSHTransport:  probeTransport,
			StateDir:      *state,
			ControlSocket: *controlSocket,
			Mode:          *tailnetMode,
		})
		if pe != nil {
			return pe
		}
		probe, pe := bootstrap.InspectHostWithOptions(context.Background(), pos[0], port, opts)
		if pe != nil {
			return pe
		}
		return output(probe)
	case "ssh-bootstrap":
		if len(a) != 2 || a[1] != "-" {
			return errors.New("ssh-bootstrap - (reads JSON request from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req bootstrap.Request
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		if req.Packages, re = setupPackages(*state); re != nil {
			return re
		}
		if req.Port == 0 {
			req.Port = 22
		}
		var upgrade *storage.SSHHost
		if req.SSHHostID != "" {
			host, err := s.SSHHost(context.Background(), req.SSHHostID)
			if err != nil {
				return err
			}
			if (!req.AutoPair && !req.Reinstall) || req.Host != host.Host || req.User != host.User || req.Port != host.Port || req.ExpectedHostKey != host.Fingerprint {
				return errors.New("SSH agent maintenance requires the verified saved account")
			}
			if req.Reinstall {
				req.ServiceUser = host.ServiceUser
				req.Transport = host.Transport
			}
			upgrade = &host
		} else if req.Reinstall {
			return errors.New("save and verify the SSH account before reinstalling Covey")
		}
		if req.PreferredRoute == "" && req.Transport == "tailnet" {
			req.PreferredRoute = "tailnet"
		}
		req.LocalIface = *iface
		req.LocalCIDR = *cidr
		req.Tailnet, re = sshOptions(context.Background(), s, bootstrap.TailnetOptions{
			SSHTransport:  req.Transport,
			StateDir:      *state,
			ControlSocket: *controlSocket,
			Mode:          *tailnetMode,
		})
		if re != nil {
			return re
		}
		if len(req.Relays) > 0 {
			// Relays are opt-in per install: only the ones the user picked.
			ownerRelay, _ := s.RelaySettings(context.Background())
			if !ownerRelay.Enabled || !ownerRelay.IsOwner(id.ID) {
				return errors.New("set up covey-relay on this device before choosing relays for a new device")
			}
			switch req.RelayClass {
			case "":
				req.RelayClass = "limited"
			case "limited", "trusted":
			default:
				return errors.New("relay_class must be limited or trusted")
			}
			req.RelayJoin = []string{"relay", "join", "--fleet", id.ID}
			for _, name := range req.Relays {
				found := false
				for _, r := range ownerRelay.Relays {
					if r.Name == name {
						target := r.URL
						if r.Fallback != "" {
							target += "," + r.Fallback
						}
						req.RelayJoin = append(req.RelayJoin, "--relay", r.Name+"="+target)
						found = true
					}
				}
				if !found {
					return fmt.Errorf("unknown relay %q", name)
				}
			}
		}
		for i, tag := range req.Tags {
			norm, terr := storage.NormalizeACLTag(tag)
			if terr != nil {
				return terr
			}
			req.Tags[i] = norm
		}
		setupCtx, cancelSetup := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancelSetup()
		res, be := bootstrap.Bootstrap(setupCtx, s, id, req)
		if be != nil {
			if !res.AgentInstalled {
				return be
			}
			res.SetupError = be.Error()
		}
		if res.PairedPeerID != "" {
			if req.Server && res.ServerError == "" {
				notePeerKind(s, *state, res.PairedPeerID, protocol.DeviceKindServer)
			}
			if err := recordBootstrapSSHAccount(context.Background(), s, req, res, upgrade); err != nil {
				res.AssociationError = err.Error()
			}
			if len(req.Tags) > 0 {
				if _, err := s.SetPeerTags(context.Background(), res.PairedPeerID, req.Tags); err != nil {
					res.TagsError = err.Error()
				}
			}
			if req.Group != "" {
				if err := s.SetPeerGroup(context.Background(), res.PairedPeerID, req.Group); err != nil {
					res.GroupError = err.Error()
				}
			}
			if res.RelayJoined {
				// The user chose relays and their access for this device during setup.
				if cfg, err := s.RelaySettings(context.Background()); err == nil {
					if cfg.Peers[res.PairedPeerID] != req.RelayClass {
						cfg.Peers[res.PairedPeerID] = req.RelayClass
						if _, err = s.SaveRelaySettings(context.Background(), cfg); err == nil {
							pctx, pcancel := context.WithTimeout(context.Background(), 20*time.Second)
							if _, perr := pushRelayPolicy(pctx, s, id); perr != nil {
								res.RelayError = "policy push: " + perr.Error()
							}
							pcancel()
						}
					}
				}
			}
		}
		if res.RelayHost != "" {
			// The new Server Agent relays for this device's devices: add it to this device's
			// relays (the relay may take a moment to start) and push the policy.
			var addErr error
			for i := 0; i < 10; i++ {
				actx, acancel := context.WithTimeout(context.Background(), 10*time.Second)
				_, _, addErr = addRelayHost(actx, s, id, res.RelayHost, id.ID)
				acancel()
				if addErr == nil {
					res.Steps = append(res.Steps, "Added relay "+req.RelayName+" to this device's relays")
					break
				}
				time.Sleep(time.Second)
			}
			if addErr != nil {
				res.RelayError = "add the new relay: " + addErr.Error()
			}
		}
		return output(res)
	case "ssh-uninstall", "ssh-uninstall-host":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("ssh-uninstall DEVICE_ID - or ssh-uninstall-host SSH_HOST_ID - (reads JSON credentials from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req bootstrap.UninstallRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		fromSSH := a[0] == "ssh-uninstall-host"
		if fromSSH {
			host, err := s.SSHHost(context.Background(), a[1])
			if err != nil {
				return err
			}
			req.Host, req.Port, req.User, req.ExpectedHostKey = host.Host, host.Port, host.User, host.Fingerprint
			req.ServiceUser = host.ServiceUser
			req.Transport = host.Transport
		} else if _, err := s.Peer(a[1]); err != nil {
			return err
		}
		req.Tailnet, re = sshOptions(context.Background(), s, bootstrap.TailnetOptions{
			SSHTransport:  req.Transport,
			StateDir:      *state,
			ControlSocket: *controlSocket,
			Mode:          *tailnetMode,
		})
		if re != nil {
			return re
		}
		uctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		defer cancel()
		peerID := a[1]
		if fromSSH {
			var err error
			peerID, err = bootstrap.UninstallSSHHost(uctx, req)
			if err != nil {
				return err
			}
			if _, err := s.Peer(peerID); errors.Is(err, sql.ErrNoRows) || peerID == "" {
				return output(map[string]string{"status": "uninstalled"})
			} else if err != nil {
				return fmt.Errorf("agent uninstalled, but checking local pairing failed: %w", err)
			}
		} else if err := bootstrap.Uninstall(uctx, peerID, req); err != nil {
			return err
		}
		if err := s.RemovePeer(peerID); err != nil {
			return fmt.Errorf("laptop agent was uninstalled, but local removal failed: %w", err)
		}
		return output(map[string]string{"status": "uninstalled"})
	case "ssh-run":
		if len(a) != 2 || a[1] != "-" {
			return errors.New("ssh-run - (reads JSON request from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req bootstrap.ExecRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		req.Tailnet = bootstrap.TailnetOptions{
			StateDir:      *state,
			ControlSocket: *controlSocket,
			Mode:          *tailnetMode,
		}
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		res, ce := bootstrap.RunCommandStreaming(sigCtx, req, func(stream, chunk string) {
			evt, _ := json.Marshal(map[string]any{
				"ssh_output": true,
				"stream":     stream,
				"chunk":      chunk,
			})
			fmt.Fprintln(os.Stderr, string(evt))
		})
		if ce != nil {
			return ce
		}
		return output(res)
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
	case "discover-ssh":
		var req bootstrap.DiscoverRequest
		if len(a) >= 2 && a[1] == "-" {
			rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
			if re != nil {
				return re
			}
			if len(rawReq) > 0 {
				if re = json.Unmarshal(rawReq, &req); re != nil {
					return re
				}
			}
		}
		req.Tailnet = bootstrap.TailnetOptions{
			StateDir:      *state,
			ControlSocket: *controlSocket,
			Mode:          *tailnetMode,
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer dcancel()
		found, de := bootstrap.DiscoverSSH(dctx, s, req)
		if de != nil {
			return de
		}
		return output(found)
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
	if a[0] == "pull" || a[0] == "pull-tar" {
		c.wakeFallback = true
		snapshot := os.Getenv("COVEY_PULL_LAN")
		if *requirePullPolicy && snapshot == "" {
			return errors.New("Android download network policy is unavailable")
		}
		return c.runPull(a, peer.ID, pullRoutes{
			stateDir: *state, iface: *iface, cidr: *cidr, controlSocket: *controlSocket,
			tailnetMode: *tailnetMode, wgBackend: *wgBackend,
			manualLAN: *manualLANContext || isManualLAN(*iface), wgTunnelOnly: *wgTunnelOnly,
			policy: pullPolicy{snapshot: snapshot},
		})
	}
	if a[0] == "stream-serve" {
		return c.runStreamServe(ctx, *state, peer.ID, a)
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
	case "file-push", "file-remove":
		if c.selectedTransport != "lan" || !candidate.Direct {
			return errors.New("Termux file management needs a local network connection")
		}
		if !slices.Contains(c.verifiedDevice.Features, protocol.TermuxFilesFeature) {
			return errors.New("update the Termux companion to enable copying and moving files")
		}
		if a[0] == "file-push" {
			return pushTermuxFiles(ctx, cl, a)
		}
		return removeTermuxFiles(ctx, cl, a)

	case "sync-control":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("invalid sync control request")
		}
		if !slices.Contains(c.verifiedDevice.Features, protocol.SyncControlFeature) {
			return errors.New("update Covey on this endpoint to enable GUI folder sync")
		}
		request, e := readSyncControl()
		if e != nil {
			return e
		}
		result, e := cl.SyncControl(ctx, request)
		if e != nil {
			return e
		}
		return output(result)
	case "agent-actions", "action":
		if !slices.Contains(c.verifiedDevice.Features, actions.Feature) {
			return errors.New("the peer does not offer approved agent actions")
		}
		return remoteAction(ctx, cl, a)
	case "server-addons":
		return serverAddonsCommand(ctx, cl, a)
	case "monitor-peer":
		var stats sysstats.Stats
		if err := cl.JSON(ctx, "/v1/monitor", nil, &stats); err != nil {
			return err
		}
		return output(stats)
	case "send-text":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("send-text PEER - (reads JSON containing a message ID and text from stdin)")
		}
		if !slices.Contains(c.verifiedDevice.Features, protocol.TextShareFeature) {
			return errors.New("the selected device does not support sharing text")
		}
		var req protocol.TextShareRequest
		dec := json.NewDecoder(io.LimitReader(os.Stdin, 6*protocol.MaxSharedTextBytes+256))
		if err = dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
			return errors.New("invalid shared text")
		}
		var receipt struct {
			ID string `json:"id"`
		}
		if err = cl.PostJSON(ctx, "/v1/share/text", req, &receipt); err != nil {
			return err
		}
		if receipt.ID != strings.ToLower(req.ID) {
			return errors.New("the peer returned a different message ID")
		}
		return output(receipt)
	case "send-file":
		if len(a) != 3 {
			return errors.New("send-file PEER LOCAL_FILE")
		}
		if !slices.Contains(c.verifiedDevice.Features, "quick-share-file-v1") {
			return errors.New("the selected device does not support receiving files")
		}
		source, err := os.Open(a[2])
		if err != nil {
			return err
		}
		defer source.Close()
		info, err := source.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > transfer.MaxSharedFileBytes {
			return errors.New("send a single regular file up to 64 MiB")
		}
		hash := xxhash.New()
		if n, err := io.Copy(hash, io.LimitReader(source, info.Size()+1)); err != nil {
			return err
		} else if n != info.Size() {
			return errors.New("source changed while hashing")
		}
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			return err
		}
		want := transfer.SharedFile{Name: info.Name(), Size: info.Size(), XXH64: fmt.Sprintf("%016x", hash.Sum64())}
		var receipt transfer.SharedFile
		sendCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		progress := &fileSendProgress{source: source, total: want.Size}
		if err := cl.SendSharedFile(sendCtx, want.Name, want.XXH64, want.Size, progress, &receipt); err != nil {
			return err
		}
		if receipt != want {
			return errors.New("the peer returned unexpected file verification")
		}
		return output(receipt)
	case "send-folder":
		if len(a) < 3 || len(a) > 4 {
			return errors.New("send-folder PEER LOCAL_FOLDER [none|gzip]")
		}
		if !slices.Contains(c.verifiedDevice.Features, transfer.SharedFolderFeature) {
			return errors.New("the selected device does not support receiving folders")
		}
		codec := "gzip"
		if len(a) == 4 {
			codec = a[3]
		}
		receipt, err := sendSharedFolder(ctx, cl, a[2], codec)
		if err != nil {
			return err
		}
		return output(receipt)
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
	case "roots":
		var roots []protocol.Root
		if err = cl.JSON(ctx, "/v1/files/roots", nil, &roots); err != nil {
			return err
		}
		return output(roots)
	case "terminal-files":
		if !slices.Contains(c.verifiedDevice.Features, protocol.TerminalFilesFeature) {
			return errors.New("the peer must support tmux folder access with Agent SSH enabled")
		}
		switch len(a) {
		case 2:
			var folders protocol.TerminalFolders
			if err = cl.JSON(ctx, protocol.TerminalFilesPath, nil, &folders); err != nil {
				return err
			}
			return output(folders)
		case 4:
			var result map[string]bool
			if err = cl.PostJSON(ctx, protocol.TerminalFilesPath, protocol.TerminalFolder{Root: a[2], Path: a[3]}, &result); err != nil {
				return err
			}
			return output(result)
		default:
			return errors.New("terminal-files PEER [ROOT PATH]")
		}
	case "preview":
		if len(a) != 4 {
			return errors.New("preview PEER ROOT PATH")
		}
		var meta protocol.Entry
		if err = cl.JSON(ctx, "/v1/files/stat", url.Values{"root": {a[2]}, "path": {a[3]}}, &meta); err != nil {
			return err
		}
		if meta.Kind != "file" {
			return errors.New("select a regular file")
		}
		data, e := cl.ReadRange(ctx, a[2], a[3], 0, min(meta.Size, textPreviewLimit))
		if e != nil {
			return e
		}
		text := strings.ToValidUTF8(string(trimPartialRune(data, meta.Size > textPreviewLimit)), "�")
		if strings.ContainsRune(text, 0) {
			text = "Binary file. Download to open with another application."
		}
		return output(map[string]any{"name": meta.Name, "text": text, "truncated": meta.Size > textPreviewLimit, "limit": textPreviewLimit})
	case "list", "stat":
		if len(a) < 3 || len(a) > 5 {
			return errors.New("list|stat PEER ROOT [RELATIVE_PATH] [PAGE]")
		}
		rel := "."
		if len(a) > 3 {
			rel = a[3]
		}
		q := url.Values{"root": {a[2]}, "path": {rel}}
		if len(a) > 4 {
			q.Set("page", a[4])
		}
		var v any
		if err = cl.JSON(ctx, "/v1/files/"+a[0], q, &v); err != nil {
			return err
		}
		return output(v)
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

func main() {
	// Privileged helpers (started by the agent itself through sudo) run
	// before flag parsing and never start the agent.
	if handled, err := remotedesk.HelperMain(os.Args[1:]); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		agentMain(os.Args[2:])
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
