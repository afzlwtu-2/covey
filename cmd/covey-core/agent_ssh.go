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

// rawPeerDial opens a raw (pre-TLS) peer stream through netgw.Dial after verifying pairing.
// Used by gateway-backed HTTP clients (client.NewGateway) where http.Transport handles mTLS.
func rawPeerDial(ctx context.Context, _ *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
	if peer, err := s.Peer(c.DeviceID); err != nil || peer.Status != "paired" {
		return nil, storage.ErrDenied
	}
	return netgw.Dial(ctx, s, c, p.Dial)
}

// dialAgentStream opens a stream through the peer gateway and records the route it used.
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
	if preferredTransport == "" {
		if saved, err := store.Connection(peerID, nil); err == nil {
			preferredTransport = saved.PreferredTransport
		}
	}
	dialOnce := func(dctx context.Context) (net.Conn, linkUse, error) {
		return dialPeerRoute(dctx, dial, store, id, peerID, stateDir, ifaceName, cidrVal, controlSock,
			tailnetModeVal, wgBackendVal, wgTunnelOnly, preferredTransport, preferredEndpoint)
	}
	var (
		conn net.Conn
		use  linkUse
		err  error
	)
	if preferredTransport == "" && !netgw.IsNoPushWake(ctx) {
		var wonUse linkUse
		conn, _, err = netgw.DefaultSwitcher.RecoverPeer(ctx, peerID, func(rctx context.Context) (net.Conn, string, error) {
			c, u, derr := dialOnce(rctx)
			if derr != nil {
				return nil, "", derr
			}
			wonUse = u
			return c, u.cand.Transport, nil
		})
		use = wonUse
	} else {
		conn, use, err = dialOnce(ctx)
	}
	if err != nil {
		return nil, "", err
	}
	use.record(ctx, peerID)
	store.RecordPeerContact(peerID, use.cand.Transport, "", time.Now())
	return conn, use.cand.Endpoint, nil
}

// In automatic mode give LAN discovery and the allowed overlays time to finish
// before asking the relay to connect (which can send FCM to a sleeping phone).
func dialPeerRoute(
	ctx context.Context,
	dial agentStreamDialer,
	store *storage.Store,
	id *auth.Identity,
	peerID string,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	preferredTransport, preferredEndpoint string,
) (net.Conn, linkUse, error) {
	if err := netgw.CheckDial(ctx, store, peerID); err != nil {
		return nil, linkUse{}, err
	}
	preferred := normalizeAgentSSHTransport(preferredTransport)
	var directErr error
	if preferred != relay.ID {
		dctx := ctx
		if preferred == "" {
			directTimeout := 8 * time.Second
			if netgw.IsNoPushWake(ctx) {
				if peerHasSavedOverlay(store, peerID) {
					directTimeout = 6 * time.Second
				} else {
					directTimeout = 2500 * time.Millisecond
				}
			}
			var cancel context.CancelFunc
			dctx, cancel = context.WithTimeout(ctx, directTimeout)
			defer cancel()
		}
		conn, _, use, err := dialAgentStreamDirect(dctx, dial, store, id, peerID, stateDir, ifaceName, cidrVal, controlSock,
			tailnetModeVal, wgBackendVal, wgTunnelOnly, preferred, preferredEndpoint)
		var rejection *client.AgentSSHError
		if err == nil || preferred != "" || errors.As(err, &rejection) {
			return conn, use, err
		}
		directErr = err
	}
	if err := ctx.Err(); err != nil {
		return nil, linkUse{}, err
	}
	policy, err := store.NetworkPolicy(ctx, nil)
	if err != nil {
		return nil, linkUse{}, err
	}
	rp, ok := relayProvider(store, id)
	if !ok || !netgw.AllowsTransport(policy, relay.ID) {
		if directErr != nil {
			return nil, linkUse{}, directErr
		}
		return nil, linkUse{}, errors.New("covey-relay is not set up or is disabled in Network settings")
	}
	if netgw.IsNoPushWake(ctx) {
		rprov, ok := rp.(*relay.Provider)
		if !ok || rprov.Client == nil || !relayPeerOnline(ctx, rprov.Client, peerID) {
			if directErr != nil {
				return nil, linkUse{}, directErr
			}
			return nil, linkUse{}, errors.New("peer is offline on relay (push wake skipped)")
		}
	}
	cand := transport.Candidate{DeviceID: peerID, Endpoint: relay.EndpointHost, Transport: relay.ID,
		PathKind: "relay", Cost: rp.NetworkCost(transport.Candidate{})}
	start := time.Now()
	conn, err := dial(ctx, id, store, rp, cand)
	if err != nil {
		return nil, linkUse{}, errors.Join(directErr, err)
	}
	cand.RTT = time.Since(start)
	return conn, linkUse{cand: cand}, nil
}

// relayPeerOnline queries relay presence without triggering an FCM push wake.
func relayPeerOnline(ctx context.Context, c *relay.Client, peerID string) bool {
	lctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	peers, _ := c.List(lctx)
	for _, p := range peers {
		if strings.EqualFold(p.ID, peerID) {
			return true
		}
	}
	return false
}

// dialAgentStreamDirect races the peer's LAN candidates (saved endpoints on this subnet, the
// same hosts and the gateway on the well-known port, mDNS answers), then tries the other
// direct transports in order, and upgrades the first reachable one with dial. When the peer
// has no saved LAN address on this subnet and was not last seen on LAN, saved overlays
// (Tailscale/WireGuard) race alongside LAN after a brief headstart instead of waiting for
// mDNS to time out first.
var (
	overlayDialTimeout      = 6 * time.Second
	loopbackDialTimeout     = 2 * time.Second
	overlayRaceLANHeadstart = 150 * time.Millisecond
)

func peerHasSavedOverlay(store *storage.Store, peerID string) bool {
	if store == nil {
		return false
	}
	conn, err := store.Connection(peerID, nil)
	if err != nil {
		return false
	}
	tr := normalizeAgentSSHTransport(conn.Transport)
	if strings.TrimSpace(conn.Endpoint) != "" && (tr == "tailnet" || tr == "wireguard") {
		return true
	}
	return strings.TrimSpace(conn.TailnetEndpoint) != "" || strings.TrimSpace(conn.WireGuardEndpoint) != ""
}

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
		if ep == "" || (tr != "adb" && tr != "ssh" && tr != "tailnet" && tr != "wireguard") {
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
		if preferredTransport == "" || preferredTransport == "ssh" {
			add("ssh", conn.SshEndpoint)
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

	type directOutcome struct {
		conn net.Conn
		ep   string
		use  linkUse
		err  error
	}

	tryLAN := func(lctx context.Context) directOutcome {
		start := time.Now()
		lanCtx := lctx
		cancelLAN := func() {}
		if preferredTransport == "" {
			budget := 2500 * time.Millisecond
			if directRecentlyWorked(stateDir, peerID, time.Now()) {
				budget = 4 * time.Second
			}
			lanCtx, cancelLAN = context.WithTimeout(lctx, budget)
		}
		conn, ep, err := raceLAN(lanCtx, store, peerID, stateDir, lanProv, lanExplicit, func(ctx context.Context, cand transport.Candidate) (net.Conn, error) {
			return dial(ctx, id, store, lanProv, cand)
		})
		cancelLAN()
		if err == nil {
			u := linkUse{cand: transport.Candidate{DeviceID: peerID, Endpoint: ep, Transport: "lan", Interface: lanProv.Interface, Direct: true, Cost: lanProv.NetworkCost(transport.Candidate{})}}
			u.cand.RTT = time.Since(start)
			return directOutcome{conn: conn, ep: ep, use: u}
		}
		return directOutcome{err: err}
	}

	tryOverlays := func(octx context.Context) directOutcome {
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
			timeout := 6 * time.Second
			if preferredTransport == "" {
				if a.tr == "tailnet" || a.tr == "wireguard" {
					timeout = overlayDialTimeout
				} else {
					timeout = loopbackDialTimeout
				}
			}
			dctx, dcancel := context.WithTimeout(octx, timeout)
			start := time.Now()
			conn, err := dial(dctx, id, store, prov, cand)
			dcancel()
			if err == nil {
				cand.RTT = time.Since(start)
				u := linkUse{cand: cand}
				if a.tr == "tailnet" {
					u.refresh = prov.Probe
				}
				return directOutcome{conn: conn, ep: a.ep, use: u}
			}
			lastErr = fmt.Errorf("%s %s: %w", a.tr, a.ep, err)
			var rejection *client.AgentSSHError
			if errors.As(err, &rejection) {
				return directOutcome{err: err}
			}
		}
		return directOutcome{err: lastErr}
	}

	lanLikely := func() bool {
		if lanProv == nil {
			return false
		}
		if directRecentlyWorked(stateDir, peerID, time.Now()) {
			return true
		}
		if store != nil && store.LastPeerContact(peerID).Transport == "lan" {
			return true
		}
		for _, ep := range lanExplicit {
			if ep = strings.TrimSpace(ep); ep != "" && lanProv.Check(ep) == nil {
				return true
			}
		}
		if store != nil {
			if recs, err := store.EndpointRecords(peerID); err == nil {
				for _, r := range recs {
					if r.Endpoint != "" && lanProv.Check(r.Endpoint) == nil {
						return true
					}
				}
			}
		}
		return false
	}

	var won linkUse
	var lanErr error
	var lastErr error

	// When the peer has saved overlays and no reason to expect it on this LAN (for example a
	// remote Server Agent or an off-LAN device), give LAN a short headstart so a peer on the
	// same LAN still wins, then race overlays concurrently instead of blocking 2.5s on mDNS.
	if wantLAN && len(attempts) > 0 && preferredTransport == "" && !lanLikely() {
		if _, err := providerFor("lan"); err != nil {
			lanErr = err
		} else {
			raceCtx, raceCancel := context.WithCancel(ctx)
			defer raceCancel()
			lanCh := make(chan directOutcome, 1)
			go func() { lanCh <- tryLAN(raceCtx) }()

			timer := time.NewTimer(overlayRaceLANHeadstart)
			lanDone := false
			var lanRes directOutcome
			select {
			case lanRes = <-lanCh:
				timer.Stop()
				lanDone = true
			case <-timer.C:
			case <-raceCtx.Done():
				timer.Stop()
			}
			if lanDone {
				if lanRes.err == nil {
					return lanRes.conn, lanRes.ep, lanRes.use, nil
				}
				var rejection *client.AgentSSHError
				if errors.As(lanRes.err, &rejection) {
					return nil, "", won, lanRes.err
				}
				lanErr = lanRes.err
			} else {
				ovCh := make(chan directOutcome, 1)
				go func() { ovCh <- tryOverlays(raceCtx) }()
				ovDone := false
				for !lanDone || !ovDone {
					select {
					case res := <-lanCh:
						lanDone = true
						if res.err == nil {
							raceCancel()
							if !ovDone {
								go func() {
									if late := <-ovCh; late.conn != nil {
										_ = late.conn.Close()
									}
								}()
							}
							return res.conn, res.ep, res.use, nil
						}
						var rejection *client.AgentSSHError
						if errors.As(res.err, &rejection) {
							raceCancel()
							if !ovDone {
								go func() {
									if late := <-ovCh; late.conn != nil {
										_ = late.conn.Close()
									}
								}()
							}
							return nil, "", won, res.err
						}
						lanErr = res.err
					case res := <-ovCh:
						ovDone = true
						if res.err == nil {
							raceCancel()
							if !lanDone {
								go func() {
									if late := <-lanCh; late.conn != nil {
										_ = late.conn.Close()
									}
								}()
							}
							return res.conn, res.ep, res.use, nil
						}
						var rejection *client.AgentSSHError
						if errors.As(res.err, &rejection) {
							raceCancel()
							if !lanDone {
								go func() {
									if late := <-lanCh; late.conn != nil {
										_ = late.conn.Close()
									}
								}()
							}
							return nil, "", won, res.err
						}
						lastErr = res.err
					}
				}
				goto done
			}
		}
	} else if wantLAN {
		if _, err := providerFor("lan"); err != nil {
			lanErr = err
		} else {
			res := tryLAN(ctx)
			if res.err == nil {
				return res.conn, res.ep, res.use, nil
			}
			var rejection *client.AgentSSHError
			if errors.As(res.err, &rejection) {
				return nil, "", won, res.err
			}
			lanErr = res.err
		}
	}

	if len(attempts) > 0 {
		res := tryOverlays(ctx)
		if res.err == nil {
			return res.conn, res.ep, res.use, nil
		}
		var rejection *client.AgentSSHError
		if errors.As(res.err, &rejection) {
			return nil, "", won, res.err
		}
		lastErr = res.err
	}

done:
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
