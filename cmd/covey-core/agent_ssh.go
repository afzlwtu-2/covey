package main

import (
	"bufio"
	"bytes"
	"context"
	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/client"
	"covey/internal/discovery"
	"covey/internal/netgw"
	"covey/internal/storage"
	"covey/internal/tailnetipc"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/internal/transport/relay"
	"covey/internal/transport/wireguard"
	"covey/protocol"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func slugifyPeerName(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// sshPeerNames is how `ssh NAME` reaches one paired device. The name the device sets for
// itself wins; a name set on this device stands in until the device has one of its own.
type sshPeerNames struct {
	Peer       storage.Peer
	SSHName    string   // effective explicit name, or ""
	Source     string   // "device", "local" or ""
	Advertised string   // the name the device set for itself
	Local      string   // the name set on this device
	Automatic  []string // names derived from the device name and alias
}

func peerSSHNames(store *storage.Store, p storage.Peer) sshPeerNames {
	n := sshPeerNames{Peer: p}
	n.Advertised, n.Local = store.PeerSSHNames(p.ID)
	switch {
	case n.Advertised != "":
		n.SSHName, n.Source = n.Advertised, "device"
	case n.Local != "":
		n.SSHName, n.Source = n.Local, "local"
	}
	seen := map[string]bool{"": true, n.SSHName: true}
	for _, raw := range []string{p.Alias, protocol.DeviceDisplayName(p.Name), p.Name} {
		if slug := storage.NormalizeSSHName(slugifyPeerName(raw)); !seen[slug] {
			seen[slug] = true
			n.Automatic = append(n.Automatic, slug)
		}
	}
	return n
}

func pairedSSHNames(store *storage.Store) ([]sshPeerNames, error) {
	peers, err := store.Peers()
	if err != nil {
		return nil, err
	}
	out := []sshPeerNames{}
	for _, p := range peers {
		if p.Status == "paired" {
			out = append(out, peerSSHNames(store, p))
		}
	}
	return out, nil
}

// trimCoveyHost strips the forms that always mean "through Covey": db.NAME and NAME.covey.
func trimCoveyHost(query string) string {
	q := strings.TrimSpace(query)
	if i := strings.LastIndexByte(q, '@'); i >= 0 {
		q = q[i+1:]
	}
	q = strings.TrimPrefix(q, "db.")
	q = strings.TrimSuffix(strings.TrimSuffix(q, "."), ".covey")
	return q
}

func matchAgentSSHPeer(store *storage.Store, query string) (storage.Peer, bool) {
	q := trimCoveyHost(query)
	if q == "" {
		return storage.Peer{}, false
	}
	qLower := strings.ToLower(q)
	all, err := pairedSSHNames(store)
	if err != nil {
		return storage.Peer{}, false
	}
	var exact, named, slugs []storage.Peer
	for _, n := range all {
		p := n.Peer
		if p.ID == qLower || (len(qLower) >= 8 && strings.HasPrefix(p.ID, qLower)) {
			exact = append(exact, p)
			continue
		}
		if n.SSHName != "" && n.SSHName == qLower {
			named = append(named, p)
			continue
		}
		disp := protocol.DeviceDisplayName(p.Name)
		if strings.EqualFold(p.Name, q) || strings.EqualFold(disp, q) ||
			(p.Alias != "" && (strings.EqualFold(p.Alias, q) || slugifyPeerName(p.Alias) == qLower)) ||
			slugifyPeerName(disp) == qLower || slugifyPeerName(p.Name) == qLower {
			slugs = append(slugs, p)
		}
	}
	switch {
	case len(exact) == 1:
		return exact[0], true
	case len(exact) > 1:
		return storage.Peer{}, false
	case len(named) == 1:
		return named[0], true
	case len(named) == 0 && len(slugs) == 1:
		return slugs[0], true
	}
	return storage.Peer{}, false
}

func normalizeAgentSSHTransport(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return ""
	case "lan", "direct", "direct-lan", "direct-lan-v1", "lan-v1", "wifi-direct", "wifi-direct-v1", "hotspot", "direct-hotspot-v1", "p2p":
		return "lan"
	case "wireguard", "wireguard-v1", "wg":
		return "wireguard"
	case "tailnet", "tailscale", "tailscale-v1", "tsnet":
		return "tailnet"
	case "adb", "adb-v1", "usb", "usb-v1":
		return "adb"
	case "ssh":
		return "ssh"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

type agentStreamDialer func(context.Context, *auth.Identity, *storage.Store, transport.Provider, transport.Candidate) (net.Conn, error)

func dialAgentSSHStream(
	ctx context.Context,
	store *storage.Store,
	id *auth.Identity,
	peerID string,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	preferredTransport, preferredEndpoint string,
) (net.Conn, string, error) {
	return dialAgentStream(netgw.WithFeature(ctx, "ssh"), client.DialAgentSSH, store, id, peerID, stateDir, ifaceName, cidrVal, controlSock,
		tailnetModeVal, wgBackendVal, wgTunnelOnly, preferredTransport, preferredEndpoint)
}

// relayHeadStart gives direct routes a moment before covey-relay joins the race.
const relayHeadStart = 1200 * time.Millisecond

// dialAgentStream races the direct routes (LAN, WireGuard, Tailscale, ADB) against
// covey-relay, which starts after a short head start, and keeps the first stream.
// After a relay connection it learns the peer's LAN address over the authenticated
// stream so the next connection can go direct.
func dialAgentStream(
	ctx context.Context,
	dial agentStreamDialer,
	store *storage.Store,
	id *auth.Identity,
	peerID string,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	preferredTransport, preferredEndpoint string,
) (net.Conn, string, error) {
	if err := netgw.CheckDial(ctx, store, peerID); err != nil {
		return nil, "", err
	}
	preferred := normalizeAgentSSHTransport(preferredTransport)
	// The winning route is recorded for the app's link badge (terminal, desktop).
	var directLink linkUse
	direct := func(ctx context.Context) (net.Conn, string, error) {
		conn, ep, use, err := dialAgentStreamDirect(ctx, dial, store, id, peerID, stateDir, ifaceName, cidrVal, controlSock,
			tailnetModeVal, wgBackendVal, wgTunnelOnly, preferredTransport, preferredEndpoint)
		directLink = use
		return conn, ep, err
	}
	directOnly := func(ctx context.Context) (net.Conn, string, error) {
		conn, ep, err := direct(ctx)
		if err == nil {
			directLink.record(ctx, peerID)
		}
		return conn, ep, err
	}
	if preferred != "" && preferred != relay.ID {
		return directOnly(ctx)
	}
	rp, ok := relayProvider(store, id)
	if ok {
		if policy, err := store.NetworkPolicy(ctx, nil); err != nil || !networkAllowsTransport(policy, relay.ID) {
			ok = false
		}
	}
	if !ok {
		if preferred == relay.ID {
			return nil, "", errors.New("covey-relay is not set up or is disabled in Network settings")
		}
		return directOnly(ctx)
	}
	relayLink := linkUse{cand: transport.Candidate{DeviceID: peerID, Endpoint: relay.EndpointHost, Transport: relay.ID, PathKind: "relay"}}
	viaRelay := func(ctx context.Context) (net.Conn, string, error) {
		start := time.Now()
		conn, err := dial(ctx, id, store, rp, transport.Candidate{DeviceID: peerID, Endpoint: relay.EndpointHost, Transport: relay.ID})
		if err == nil {
			relayLink.cand.RTT = time.Since(start)
			go learnLANViaRelay(store, id, rp, peerID, ifaceName, cidrVal)
		}
		return conn, relay.EndpointHost, err
	}
	if preferred == relay.ID {
		conn, ep, err := viaRelay(ctx)
		if err == nil {
			relayLink.record(ctx, peerID)
		}
		return conn, ep, err
	}

	type result struct {
		conn    net.Conn
		ep      string
		err     error
		isRelay bool
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, 2)
	go func() {
		conn, ep, err := direct(ctx)
		results <- result{conn, ep, err, false}
	}()
	headStart := relayHeadStart
	if directRecentlyWorked(stateDir, peerID, time.Now()) {
		// A direct route answered moments ago (a relay stream just moved off the relay): give
		// it time to finish its handshake instead of landing on the relay again.
		headStart = directHeadStart
	}
	go func() {
		select {
		case <-time.After(headStart):
		case <-ctx.Done():
			results <- result{err: ctx.Err(), isRelay: true}
			return
		}
		conn, ep, err := viaRelay(ctx)
		results <- result{conn, ep, err, true}
	}()
	var directErr, relayErr error
	for i := range 2 {
		r := <-results
		if r.err == nil {
			cancel()
			if i == 0 {
				go func() { // close a slower second stream
					if late := <-results; late.conn != nil {
						_ = late.conn.Close()
					}
				}()
			}
			if r.isRelay {
				relayLink.record(ctx, peerID)
			} else {
				directLink.record(ctx, peerID)
			}
			return r.conn, r.ep, nil
		}
		if r.isRelay {
			relayErr = r.err
		} else {
			directErr = r.err
			// The agent itself refused the service; the relay would reach the same agent.
			var rejection *client.AgentSSHError
			if errors.As(r.err, &rejection) {
				return nil, "", r.err
			}
		}
	}
	if directErr != nil && relayErr != nil {
		return nil, "", fmt.Errorf("%w; covey-relay: %v", directErr, relayErr)
	}
	return nil, "", errors.Join(directErr, relayErr)
}

// learnLANViaRelay asks the peer for its LAN listener over the relay (inside mTLS), then
// verifies it directly. Only addresses inside this device's approved subnet are tried.
func learnLANViaRelay(store *storage.Store, id *auth.Identity, rp transport.Provider, peerID, ifaceName, cidrVal string) {
	lanProv, err := direct.NewCIDR(ifaceName, cidrVal)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc := client.New(id, store, rp, transport.Candidate{DeviceID: peerID, Endpoint: relay.EndpointHost, Transport: relay.ID})
	defer rc.Close()
	var device protocol.Device
	if err := rc.JSON(ctx, "/v1/device", nil, &device); err != nil || device.ID != peerID || device.Capabilities == nil {
		return
	}
	network := lanProv.Interface + ":" + lanProv.Address.String() + ":" + lanProv.Prefix.String()
	for _, ep := range device.Capabilities.LANEndpoints {
		if lanProv.Check(ep) != nil {
			continue
		}
		cand := transport.Candidate{DeviceID: peerID, Endpoint: ep, Interface: lanProv.Interface, Transport: lanProv.ID(), Direct: true}
		lc := client.New(id, store, lanProv, cand)
		var verified protocol.Device
		err := lc.JSON(ctx, "/v1/device", nil, &verified)
		lc.Close()
		if err == nil && verified.ID == peerID {
			_ = store.CacheEndpoint(peerID, network, ep)
			return
		}
	}
}

// dialAgentStreamDirect races the peer's LAN candidates (saved endpoints on this subnet, the
// same hosts and the gateway on the well-known port, mDNS answers), then tries the other
// direct transports in order, and upgrades the first reachable one with dial.
func dialAgentStreamDirect(
	ctx context.Context,
	dial agentStreamDialer,
	store *storage.Store,
	id *auth.Identity,
	peerID string,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	preferredTransport, preferredEndpoint string,
) (net.Conn, string, linkUse, error) {
	preferredTransport = normalizeAgentSSHTransport(preferredTransport)
	type attempt struct {
		tr string
		ep string
	}
	var attempts []attempt
	seen := map[attempt]struct{}{}
	add := func(tr, ep string) {
		ep = strings.TrimSpace(ep)
		tr = normalizeAgentSSHTransport(tr)
		if tr == "" || ep == "" || tr == "lan" {
			return
		}
		a := attempt{tr: tr, ep: ep}
		if _, ok := seen[a]; ok {
			return
		}
		seen[a] = struct{}{}
		attempts = append(attempts, a)
	}
	wantLAN := preferredTransport == "" || preferredTransport == "lan"
	var lanExplicit []string

	if preferredEndpoint != "" {
		tr := preferredTransport
		if tr == "" {
			tr = "lan"
		}
		if tr == "lan" {
			lanExplicit = append(lanExplicit, preferredEndpoint)
		}
		add(tr, preferredEndpoint)
	}
	if conn, err := store.Connection(peerID, nil); err == nil {
		connTr := normalizeAgentSSHTransport(conn.Transport)
		if connTr == "lan" && wantLAN {
			lanExplicit = append(lanExplicit, conn.Endpoint)
		} else if preferredTransport == "" || preferredTransport == connTr {
			add(connTr, conn.Endpoint)
		}
		if wantLAN {
			lanExplicit = append(lanExplicit, conn.LanEndpoint)
		}
		if preferredTransport == "" || preferredTransport == "wireguard" {
			add("wireguard", conn.WireGuardEndpoint)
		}
		if preferredTransport == "" || preferredTransport == "tailnet" {
			add("tailnet", conn.TailnetEndpoint)
		}
		if preferredTransport == "" || preferredTransport == "adb" {
			add("adb", conn.AdbEndpoint)
		}
	}

	var lanProv *direct.Provider
	if dp, err := direct.NewCIDR(ifaceName, cidrVal); err == nil {
		lanProv = dp
		lanProv.Discovery = func(dctx context.Context) ([]transport.Candidate, error) {
			return discovery.Browse(dctx, lanProv)
		}
	}

	var overlayTailnet transport.Provider
	var overlayWG transport.Provider
	providerFor := func(tr string) (transport.Provider, error) {
		policy, err := store.NetworkPolicy(ctx, nil)
		if err != nil {
			return nil, err
		}
		if !netgw.AllowsTransport(policy, tr) {
			return nil, errors.New("Route disabled in Network settings")
		}
		switch tr {
		case "lan":
			if lanProv == nil {
				return nil, errors.New("LAN interface unavailable")
			}
			return lanProv, nil
		case "adb", "ssh":
			return direct.NewCIDR("lo", "127.0.0.1/8")
		case "tailnet":
			if overlayTailnet == nil {
				p, err := openOverlay(ctx, stateDir, controlSock, tailnetModeVal)
				if err != nil {
					return nil, err
				}
				overlayTailnet = p
			}
			return overlayTailnet, nil
		case "wireguard":
			if overlayWG == nil {
				overlayWG = &wireguard.Provider{
					StateDir:    stateDir,
					Control:     tailnetipc.Client{Socket: filepath.Join(stateDir, "wireguard", "control.sock")},
					BackendMode: wgBackendVal,
					TunnelOnly:  wgTunnelOnly,
				}
			}
			return overlayWG, nil
		default:
			return nil, fmt.Errorf("unsupported transport %q", tr)
		}
	}

	var won linkUse
	var lanErr error
	if wantLAN {
		if _, err := providerFor("lan"); err != nil {
			lanErr = err
		} else {
			start := time.Now()
			conn, ep, err := raceLAN(ctx, store, peerID, stateDir, lanProv, lanExplicit, func(ctx context.Context, cand transport.Candidate) (net.Conn, error) {
				return dial(ctx, id, store, lanProv, cand)
			})
			if err == nil {
				won = linkUse{cand: transport.Candidate{DeviceID: peerID, Endpoint: ep, Transport: "lan", Interface: lanProv.Interface, Direct: true}}
				won.cand.RTT = time.Since(start)
				return conn, ep, won, nil
			}
			var rejection *client.AgentSSHError
			if errors.As(err, &rejection) {
				return nil, "", won, err
			}
			lanErr = err
		}
	}

	var lastErr error
	for _, a := range attempts {
		prov, err := providerFor(a.tr)
		if err != nil {
			lastErr = err
			continue
		}
		cand := transport.Candidate{
			DeviceID:  peerID,
			Endpoint:  a.ep,
			Transport: a.tr,
			Direct:    a.tr == "adb",
		}
		dctx, dcancel := context.WithTimeout(ctx, 6*time.Second)
		start := time.Now()
		conn, err := dial(dctx, id, store, prov, cand)
		dcancel()
		if err == nil {
			cand.RTT = time.Since(start)
			won = linkUse{cand: cand}
			if a.tr == "tailnet" {
				won.refresh = prov.Probe
			}
			return conn, a.ep, won, nil
		}
		lastErr = fmt.Errorf("%s %s: %w", a.tr, a.ep, err)
		var rejection *client.AgentSSHError
		if errors.As(err, &rejection) {
			return nil, "", won, err
		}
	}
	switch {
	case lanErr != nil && lastErr != nil:
		return nil, "", won, fmt.Errorf("%w; %w", lanErr, lastErr)
	case lanErr != nil:
		return nil, "", won, lanErr
	case lastErr != nil:
		return nil, "", won, lastErr
	}
	return nil, "", won, errors.New("no reachable Covey endpoint for paired peer; open Devices or pass --endpoint")
}

// raceLAN finds peer on lanProv's LAN with try (a stream dial or an authenticated request),
// caches the endpoint that answered for this network, drops endpoints that refused and the
// older ports of the host that answered, and otherwise explains what it tried.
func raceLAN[T any](ctx context.Context, store *storage.Store, peerID, stateDir string, lanProv *direct.Provider,
	explicit []string, try func(context.Context, transport.Candidate) (T, error)) (T, string, error) {
	var zero T
	plan := planLAN(store, peerID, lanProv, lanGateway(stateDir, lanProv.Interface), explicit...)
	discover := func(dctx context.Context) []string {
		dctx, cancel := context.WithTimeout(dctx, 2*time.Second)
		defer cancel()
		cands, err := lanProv.DiscoverCandidates(dctx)
		if err != nil {
			return nil
		}
		var out []string
		for _, c := range cands {
			if c.DeviceID == peerID {
				out = append(out, c.Endpoint)
			}
		}
		return out
	}
	attempt := func(actx context.Context, ep string) (T, error) {
		actx, cancel := context.WithTimeout(actx, 6*time.Second)
		defer cancel()
		return try(actx, transport.Candidate{DeviceID: peerID, Endpoint: ep, Interface: lanProv.Interface,
			Transport: lanProv.ID(), Direct: true, Observed: time.Now(), Cost: lanProv.NetworkCost(transport.Candidate{})})
	}
	v, ep, errs := raceEndpoints(ctx, plan.Endpoints, discover, attempt, closeIfCloser[T])
	for _, e := range errs {
		if e.Endpoint != "" && isRefused(e.Err) {
			_ = store.ForgetEndpoint(peerID, e.Endpoint)
		}
	}
	if ep != "" {
		network := lanProv.Interface + ":" + lanProv.Address.String() + ":" + lanProv.Prefix.String()
		_ = store.CacheEndpoint(peerID, network, ep)
		_ = store.ForgetOtherPorts(peerID, ep)
		return v, ep, nil
	}
	for _, e := range errs {
		var rejection *client.AgentSSHError
		if errors.As(e.Err, &rejection) {
			return zero, "", e.Err
		}
	}
	return zero, "", lanFailure(lanProv, plan, errs, true)
}

// closeIfCloser closes a connection or client won by a slower LAN attempt.
func closeIfCloser[T any](v T) {
	switch c := any(v).(type) {
	case interface{ Close() error }:
		_ = c.Close()
	case interface{ Close() }:
		c.Close()
	}
}

type agentSSHRunRequest struct {
	PeerID    string `json:"peer_id"`
	Command   string `json:"command"`
	Endpoint  string `json:"endpoint,omitempty"`
	Transport string `json:"transport,omitempty"`
}

func runAgentSSHCommand(
	ctx context.Context,
	store *storage.Store,
	id *auth.Identity,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	req agentSSHRunRequest,
	onChunk func(stream, chunk string),
) (bootstrap.ExecResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return bootstrap.ExecResult{}, errors.New("command required")
	}
	conn, ep, err := dialAgentSSHStream(
		ctx, store, id, req.PeerID,
		stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal, wgTunnelOnly,
		req.Transport, req.Endpoint,
	)
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	sshClient, err := bootstrap.NewAgentSSHClient(ctx, conn, ep)
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	defer sshClient.Close()

	sess, err := sshClient.NewSession()
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	defer sess.Close()

	stdoutPipe, err := sess.StdoutPipe()
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	stderrPipe, err := sess.StderrPipe()
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	if err = sess.Start(req.Command); err != nil {
		return bootstrap.ExecResult{}, err
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	var cbMu sync.Mutex
	var readersWG sync.WaitGroup
	readPipe := func(streamName string, r io.Reader, dst *bytes.Buffer) {
		defer readersWG.Done()
		buf := make([]byte, 4096)
		for {
			n, rerr := r.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				dst.WriteString(chunk)
				if onChunk != nil {
					cbMu.Lock()
					onChunk(streamName, chunk)
					cbMu.Unlock()
				}
			}
			if rerr != nil {
				return
			}
		}
	}
	readersWG.Add(2)
	go readPipe("stdout", stdoutPipe, &stdoutBuf)
	go readPipe("stderr", stderrPipe, &stderrBuf)
	readersWG.Wait()
	waitErr := sess.Wait()
	exitCode := 0
	if waitErr != nil {
		var exitErr interface{ ExitStatus() int }
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitStatus()
		} else {
			return bootstrap.ExecResult{
				Host:     ep,
				Stdout:   stdoutBuf.String(),
				Stderr:   stderrBuf.String(),
				ExitCode: -1,
			}, waitErr
		}
	}
	return bootstrap.ExecResult{
		Host:     ep,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: exitCode,
	}, nil
}

type agentTerminalRequest struct {
	PeerID    string `json:"peer_id"`
	Endpoint  string `json:"endpoint,omitempty"`
	Transport string `json:"transport,omitempty"`
	Columns   int    `json:"columns"`
	Rows      int    `json:"rows"`
}

func runAgentTerminalSession(
	ctx context.Context,
	store *storage.Store,
	id *auth.Identity,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	req agentTerminalRequest,
	frames *bufio.Scanner,
) error {
	peer, err := store.Peer(req.PeerID)
	if err != nil || peer.Status != "paired" {
		return storage.ErrDenied
	}
	conn, ep, err := dialAgentSSHStream(
		ctx, store, id, peer.ID,
		stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal, wgTunnelOnly,
		req.Transport, req.Endpoint,
	)
	if err != nil {
		return err
	}
	sshClient, err := bootstrap.NewAgentSSHClient(ctx, conn, ep)
	if err != nil {
		return err
	}
	defer sshClient.Close()
	return bootstrap.StreamSSHClientTerminal(ctx, sshClient, req.Columns, req.Rows, frames, os.Stdout, nil)
}
