package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"devicebridge/internal/auth"
	"devicebridge/internal/client"
	"devicebridge/internal/storage"
	"devicebridge/internal/transport"
	"devicebridge/internal/transport/relay"
	"devicebridge/protocol"
)

const relayUsage = `relay status
relay settings                             saved settings only, no network
relay add HOST [--fleet OWNER_ID]          add a relay by host name, IP, host:port or ws:// URL
relay remove NAME
relay setup --relay NAME=ws://HOST/.covey-relay/v1/ws[,wss://HOST/...] [--relay ...]
                                           (owner: this device signs the policy;
                                            ws:// avoids TLS-in-TLS, wss:// is the fallback)
relay join --fleet OWNER_ID --relay NAME=URL[,FALLBACK] [--relay ...]   (other devices)
relay approve PEER trusted|limited|off     (owner; pushes the policy)
relay invite-class limited|trusted|off     (owner; class for devices paired by new invitations)
relay push                                 (owner)
relay enable | relay disable
relay ping PEER                            (round trips over the relay, inside mTLS)
relay bench [--samples N]                  (owner; latency, overhead and throughput per relay)`

// relayClient builds a relay client from saved settings.
func relayClient(s *storage.Store, id *auth.Identity) (*relay.Client, storage.RelaySettings, error) {
	cfg, err := s.RelaySettings(context.Background())
	if err != nil {
		return nil, cfg, err
	}
	if !cfg.Enabled || cfg.Fleet == "" || len(cfg.Relays) == 0 {
		return nil, cfg, relay.ErrNotEnabled
	}
	signer, err := relay.NewSigner(id.Certificate)
	if err != nil {
		return nil, cfg, err
	}
	eps := make([]relay.Endpoint, 0, len(cfg.Relays))
	for _, r := range cfg.Relays {
		eps = append(eps, relay.Endpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
	}
	return &relay.Client{Signer: signer, Fleet: cfg.Fleet, Relays: eps}, cfg, nil
}

func parseRelayFlags(args []string) (fleet string, relays []storage.RelayEndpoint, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--fleet":
			if i+1 >= len(args) {
				return "", nil, errors.New("--fleet needs a device ID")
			}
			fleet = args[i+1]
			i++
		case "--relay":
			if i+1 >= len(args) {
				return "", nil, errors.New("--relay needs NAME=URL")
			}
			name, u, ok := strings.Cut(args[i+1], "=")
			if !ok {
				return "", nil, errors.New("--relay needs NAME=URL[,FALLBACK_URL]")
			}
			primary, fallback, _ := strings.Cut(u, ",")
			relays = append(relays, storage.RelayEndpoint{Name: name, URL: primary, Fallback: fallback})
			i++
		default:
			return "", nil, fmt.Errorf("unknown argument %q", args[i])
		}
	}
	return fleet, relays, nil
}

// desiredRelayPeers is the owner's approved relay devices that are still paired, and a
// digest of that set for change detection.
func desiredRelayPeers(cfg storage.RelaySettings, s *storage.Store) (map[string]string, string) {
	peers := map[string]string{}
	ids := []string{}
	for pid, class := range cfg.Peers {
		if p, e := s.Peer(pid); e == nil && p.Status == "paired" {
			peers[pid] = class
			ids = append(ids, pid+"="+class)
		}
	}
	sort.Strings(ids)
	return peers, strings.Join(ids, ",")
}

func pushRelayPolicy(ctx context.Context, s *storage.Store, id *auth.Identity) (map[string]string, error) {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Fleet != id.ID {
		return nil, errors.New("only the relay owner device can push the policy")
	}
	// Only devices that are still paired keep relay access.
	peers, _ := desiredRelayPeers(cfg, s)
	epoch := max(time.Now().UnixMilli(), cfg.Epoch+1)
	doc, err := relay.BuildPolicy(id.ID, peers, epoch)
	if err != nil {
		return nil, err
	}
	c, _, err := relayClient(s, id)
	if err != nil {
		return nil, err
	}
	results := map[string]string{}
	ok := false
	for name, e := range c.PushPolicy(ctx, doc) {
		if e != nil {
			results[name] = e.Error()
		} else {
			results[name] = "ok"
			ok = true
		}
	}
	if !ok {
		return results, errors.New("no relay accepted the policy")
	}
	// Reload: the agent may have recorded an invitation meanwhile.
	if cfg, err = s.RelaySettings(ctx); err != nil {
		return results, err
	}
	cfg.Epoch = max(cfg.Epoch, epoch)
	_, err = s.SaveRelaySettings(ctx, cfg)
	return results, err
}

// addRelayHost resolves what the user typed and adds (or replaces) that relay. The fleet is
// --fleet, else the saved one, else the relay's only owner.
func addRelayHost(ctx context.Context, s *storage.Store, id *auth.Identity, host, fleet string) (storage.RelaySettings, relay.Info, error) {
	ep, info, err := relay.ResolveHost(ctx, nil, host)
	if err != nil {
		return storage.RelaySettings{}, info, err
	}
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return cfg, info, err
	}
	switch {
	case fleet != "":
	case cfg.Fleet != "":
		fleet = cfg.Fleet
	case len(info.Fleets) == 1:
		fleet = info.Fleets[0]
	default:
		return cfg, info, errors.New("this relay serves several owners; pass --fleet OWNER_ID")
	}
	if !slices.Contains(info.Fleets, strings.ToLower(fleet)) {
		return cfg, info, fmt.Errorf("relay %s does not serve owner %s", ep.Name, short(fleet))
	}
	if cfg.Fleet != "" && cfg.Fleet != strings.ToLower(fleet) {
		return cfg, info, fmt.Errorf("this device already uses relays of owner %s; remove them first", short(cfg.Fleet))
	}
	cfg.Fleet, cfg.Enabled = fleet, true
	next := []storage.RelayEndpoint{{Name: ep.Name, URL: ep.URL, Fallback: ep.Fallback}}
	for _, r := range cfg.Relays {
		if r.Name != ep.Name {
			next = append(next, r)
		}
	}
	cfg.Relays = next
	if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
		return cfg, info, err
	}
	if cfg.Fleet == id.ID {
		_, _ = pushRelayPolicy(ctx, s, id)
	}
	return cfg, info, nil
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// joinRelays saves the owner's relays on a device that paired through an invitation.
func joinRelays(ctx context.Context, s *storage.Store, inv *protocol.RelayInvite) error {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return err
	}
	if cfg.Fleet != "" && cfg.Fleet != inv.Fleet {
		return fmt.Errorf("this device already uses relays of owner %s", short(cfg.Fleet))
	}
	cfg.Fleet, cfg.Enabled = inv.Fleet, true
	known := map[string]bool{}
	for _, r := range cfg.Relays {
		known[r.Name] = true
	}
	for _, r := range inv.Relays {
		if !known[r.Name] {
			cfg.Relays = append(cfg.Relays, storage.RelayEndpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
		}
	}
	_, err = s.SaveRelaySettings(ctx, cfg)
	return err
}

// addInvitationRelay gives an owner's invitation the relays and a join pass, and records
// which relay class the paired device will get.
func addInvitationRelay(ctx context.Context, s *storage.Store, id *auth.Identity, inv *protocol.Invitation, class string) error {
	cfg, err := s.RelaySettings(ctx)
	if err != nil || !cfg.Enabled || cfg.Fleet != id.ID || len(cfg.Relays) == 0 {
		return err
	}
	if class == "" {
		class = cfg.EffectiveInviteClass()
	}
	if class == "off" {
		return nil
	}
	signer, err := relay.NewSigner(id.Certificate)
	if err != nil {
		return err
	}
	// The pass outlives the invitation a little so the device can finish pairing.
	expires := inv.Expires.Add(15 * time.Minute)
	doc, sig := relay.SignGrant(signer, expires)
	ri := &protocol.RelayInvite{Fleet: id.ID, Grant: doc, GrantSig: sig}
	for _, r := range cfg.Relays {
		ri.Relays = append(ri.Relays, protocol.RelayEndpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
	}
	if cfg.Invites == nil {
		cfg.Invites = map[string]storage.RelayInvite{}
	}
	cfg.Invites[storage.Hash(inv.Token)] = storage.RelayInvite{Class: class, Expires: expires.Unix()}
	if _, err = s.SaveRelaySettings(ctx, cfg); err != nil {
		return err
	}
	inv.Relay = ri
	return nil
}

// pairViaRelay sends the pairing request through the inviter's relays using the join pass.
func pairViaRelay(ctx context.Context, s *storage.Store, id *auth.Identity, inv protocol.Invitation) (protocol.PairStatus, error) {
	if inv.Relay == nil || inv.Relay.Fleet != inv.ID {
		return protocol.PairStatus{}, errors.New("this invitation has no relay")
	}
	signer, err := relay.NewSigner(id.Certificate)
	if err != nil {
		return protocol.PairStatus{}, err
	}
	rc := &relay.Client{Signer: signer, Fleet: inv.Relay.Fleet, Grant: inv.Relay.Grant, GrantSig: inv.Relay.GrantSig}
	for _, r := range inv.Relay.Relays {
		rc.Relays = append(rc.Relays, relay.Endpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
	}
	cl := client.New(id, s, &relay.Provider{Client: rc}, transport.Candidate{DeviceID: inv.ID, Endpoint: relay.EndpointHost, Transport: relay.ID})
	defer cl.Close()
	status, err := cl.RequestPair(ctx, inv, id.Name)
	if err != nil {
		return status, err
	}
	return status, joinRelays(ctx, s, inv.Relay)
}

func relayCommand(s *storage.Store, id *auth.Identity, stateDir string, a []string) error {
	if len(a) < 2 {
		return errors.New(relayUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch a[1] {
	case "add":
		if len(a) != 3 && !(len(a) == 5 && a[3] == "--fleet") {
			return errors.New("relay add HOST [--fleet OWNER_ID]")
		}
		fleet := ""
		if len(a) == 5 {
			fleet = a[4]
		}
		cfg, info, err := addRelayHost(ctx, s, id, a[2], fleet)
		if err != nil {
			return err
		}
		return output(map[string]any{"added": info.Name, "relay_version": info.Version, "settings": cfg, "owner": cfg.Fleet == id.ID})
	case "remove":
		if len(a) != 3 {
			return errors.New("relay remove NAME")
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		next := cfg.Relays[:0]
		for _, r := range cfg.Relays {
			if r.Name != a[2] {
				next = append(next, r)
			}
		}
		if len(next) == len(cfg.Relays) {
			return errors.New("no relay with that name")
		}
		cfg.Relays = next
		if len(next) == 0 {
			cfg.Enabled = false
		}
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		return output(cfg)
	case "settings":
		// Saved settings only, without contacting relays (for the app's forms).
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		return output(map[string]any{"device": id.ID, "owner": cfg.Fleet != "" && cfg.Fleet == id.ID, "settings": cfg})
	case "bench":
		return relayBench(s, id, a[2:])
	case "invite-class":
		if len(a) != 3 {
			return errors.New("relay invite-class limited|trusted|off")
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		cfg.InviteClass = a[2]
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		return output(map[string]string{"invite_class": cfg.EffectiveInviteClass()})
	case "status":
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		status := map[string]any{"device": id.ID, "settings": cfg, "owner": cfg.Fleet != "" && cfg.Fleet == id.ID}
		if raw, e := os.ReadFile(filepath.Join(stateDir, relayStatusFile)); e == nil {
			status["agent"] = json.RawMessage(raw)
		}
		if c, _, err := relayClient(s, id); err == nil {
			lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
			start := time.Now()
			peers, failures := c.List(lctx)
			lcancel()
			errs := map[string]string{}
			for k, v := range failures {
				errs[k] = v.Error()
			}
			status["visible_online"] = peers
			status["relay_errors"] = errs
			status["check_ms"] = time.Since(start).Milliseconds()
		}
		return output(status)
	case "setup", "join":
		fleet, relays, err := parseRelayFlags(a[2:])
		if err != nil {
			return err
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		if a[1] == "setup" {
			if fleet != "" && fleet != id.ID {
				return errors.New("setup makes this device the owner; use join on other devices")
			}
			fleet = id.ID
		} else if fleet == "" || fleet == id.ID {
			return errors.New("join needs the owner's device ID (--fleet)")
		}
		if cfg.Fleet != strings.ToLower(fleet) {
			cfg.Peers, cfg.Epoch = map[string]string{}, 0
		}
		cfg.Fleet, cfg.Enabled = fleet, true
		if len(relays) > 0 {
			cfg.Relays = relays
		}
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		out := map[string]any{"settings": cfg}
		if a[1] == "setup" {
			res, perr := pushRelayPolicy(ctx, s, id)
			out["policy"] = res
			if perr != nil {
				out["policy_error"] = perr.Error()
			}
			out["join_command"] = joinCommand(cfg)
		}
		return output(out)
	case "approve":
		if len(a) != 4 {
			return errors.New("relay approve PEER trusted|limited|off")
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		if cfg.Fleet != id.ID {
			return errors.New("only the relay owner device approves relay access")
		}
		peer, ok := matchAgentSSHPeer(s, a[2])
		if !ok {
			return errors.New("paired peer not found")
		}
		if a[3] == "off" {
			delete(cfg.Peers, peer.ID)
		} else {
			cfg.Peers[peer.ID] = a[3]
		}
		if _, err := s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		res, err := pushRelayPolicy(ctx, s, id)
		if err != nil {
			return fmt.Errorf("saved, but policy push failed: %w (%v)", err, res)
		}
		return output(map[string]any{"peer": peer.ID, "name": peer.Name, "class": a[3], "policy": res})
	case "push":
		res, err := pushRelayPolicy(ctx, s, id)
		if err != nil {
			return fmt.Errorf("%w (%v)", err, res)
		}
		return output(map[string]any{"policy": res})
	case "enable", "disable":
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		cfg.Enabled = a[1] == "enable"
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		return output(cfg)
	case "ping":
		if len(a) != 3 {
			return errors.New("relay ping PEER")
		}
		peer, ok := matchAgentSSHPeer(s, a[2])
		if !ok {
			return errors.New("paired peer not found")
		}
		c, _, err := relayClient(s, id)
		if err != nil {
			return err
		}
		start := time.Now()
		raw, err := c.Dial(ctx, peer.ID)
		if err != nil {
			return err
		}
		joined := time.Since(start)
		via := ""
		if r, ok := raw.(interface{ RelayName() string }); ok {
			via = r.RelayName()
		}
		conn := tls.Client(raw, id.ClientTLS(peer.ID))
		defer conn.Close()
		if err := conn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("mTLS over relay: %w", err)
		}
		mtls := time.Since(start)
		// Round trips on the open stream: what interactive traffic such as a terminal feels.
		br := bufio.NewReader(conn)
		var rtts []int64
		lastStatus := 0
		for range 5 {
			t0 := time.Now()
			if _, err := io.WriteString(conn, "GET /v1/device HTTP/1.1\r\nHost: "+relay.EndpointHost+"\r\nX-DeviceBridge-Version: 1\r\n\r\n"); err != nil {
				return err
			}
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				return fmt.Errorf("request over relay: %w", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			rtts = append(rtts, time.Since(t0).Milliseconds())
			lastStatus = resp.StatusCode
		}
		return output(map[string]any{"peer": peer.ID, "relay": via,
			"stream_ms": joined.Milliseconds(), "mtls_ms": mtls.Milliseconds(), "request_rtt_ms": rtts,
			"http_status": lastStatus})
	default:
		return errors.New(relayUsage)
	}
}

func joinCommand(cfg storage.RelaySettings) string {
	parts := []string{"covey-core", "relay", "join", "--fleet", cfg.Fleet}
	for _, r := range cfg.Relays {
		target := r.URL
		if r.Fallback != "" {
			target += "," + r.Fallback
		}
		parts = append(parts, "--relay", r.Name+"="+target)
	}
	return strings.Join(parts, " ")
}

// relayProvider returns the relay transport when enabled, for agent dials.
func relayProvider(s *storage.Store, id *auth.Identity) (transport.Provider, bool) {
	c, _, err := relayClient(s, id)
	if err != nil {
		return nil, false
	}
	return &relay.Provider{Client: c}, true
}
