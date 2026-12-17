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
	"strconv"
	"strings"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/relay"
	"covey/protocol"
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
relay owners                               (the devices that may sign the relay policy)
relay owner add DEVICE_ID | remove DEVICE_ID   (owner; owners never pair with each other)
relay invite-class limited|trusted|off     (owner; class for devices paired by new invitations)
relay push                                 (owner)
relay enable | relay disable
relay doze on|off [IDLE_SECONDS]           wake on demand: drop relay connections when idle
                                           (default 120 s); relays wake the device by push
relay push-token TOKEN | --clear           the push token relays wake this device with (app)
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
	return &relay.Client{Signer: signer, Fleet: cfg.Fleet, Relays: eps, DNSCache: storeDNSCache{s}}, cfg, nil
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

// relayPeerDigest summarises what an owner has approved, and which local approvals still
// wait for a relay, so the agent knows when to push again.
func relayPeerDigest(cfg storage.RelaySettings, s *storage.Store) string {
	parts := []string{"owners=" + strings.Join(cfg.OwnerList(), ",")}
	add := func(tag string, m map[string]string) {
		ids := []string{}
		for pid, class := range m {
			status := "unknown"
			if p, e := s.Peer(pid); e == nil {
				status = p.Status
			}
			ids = append(ids, pid+"="+class+"/"+status)
		}
		sort.Strings(ids)
		parts = append(parts, tag+"="+strings.Join(ids, ","))
	}
	add("peers", cfg.Peers)
	add("dirty", cfg.Dirty)
	return strings.Join(parts, ";")
}

// relayPlan is the next policy: the relay's current one, with this owner's edits applied.
type relayPlan struct {
	owners []string
	peers  map[string]string
	epoch  int64
}

// planRelayPolicy starts from the policy the relays hold, so one owner's edit never discards
// another's, then applies this device's pending approvals and revocations. A relay too old
// to answer leaves the saved approvals as the base. edit may change owners and peers.
func planRelayPolicy(ctx context.Context, s *storage.Store, c *relay.Client, cfg storage.RelaySettings, edit func(owners *[]string, peers map[string]string) error) (relayPlan, error) {
	plan := relayPlan{owners: cfg.OwnerList(), peers: map[string]string{}, epoch: cfg.Epoch}
	for pid, class := range cfg.Peers {
		plan.peers[pid] = class
	}
	// A relay that has no policy yet (epoch 0) has nothing to merge: the saved approvals
	// are the base, which is also how an owner restores a relay that lost its state.
	if st, errs := c.PolicyState(ctx); len(errs) < len(c.Relays) && st.Epoch > 0 {
		if len(st.Owners) > 0 {
			plan.owners = st.Owners
		}
		plan.peers = st.Classes()
		plan.epoch = max(plan.epoch, st.Epoch)
	}
	for pid, class := range cfg.Dirty {
		if class == "off" {
			delete(plan.peers, pid)
		} else {
			plan.peers[pid] = class
		}
	}
	// A device this one has revoked, or has not finished pairing, has no relay access yet.
	for pid := range plan.peers {
		if p, e := s.Peer(pid); e == nil && p.Status != "paired" {
			delete(plan.peers, pid)
		}
	}
	if edit != nil {
		if err := edit(&plan.owners, plan.peers); err != nil {
			return plan, err
		}
	}
	plan.epoch = max(time.Now().UnixMilli(), plan.epoch+1)
	return plan, nil
}

// relaysRefusedOwner reports that every relay answered and refused this device (it is not an
// owner there), as opposed to relays that could not be reached.
func relaysRefusedOwner(results map[string]string) bool {
	if len(results) == 0 {
		return false
	}
	for _, r := range results {
		if !strings.HasSuffix(r, ": auth") {
			return false
		}
	}
	return true
}

// pushRelayPolicy signs and pushes the next policy. Any owner may push it.
func pushRelayPolicy(ctx context.Context, s *storage.Store, id *auth.Identity) (map[string]string, error) {
	return pushRelayPolicyWith(ctx, s, id, nil)
}

func pushRelayPolicyWith(ctx context.Context, s *storage.Store, id *auth.Identity, edit func(owners *[]string, peers map[string]string) error) (map[string]string, error) {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.IsOwner(id.ID) {
		return nil, errors.New("only a relay owner device can push the policy")
	}
	c, _, err := relayClient(s, id)
	if err != nil {
		return nil, err
	}
	plan, err := planRelayPolicy(ctx, s, c, cfg, edit)
	if err != nil {
		return nil, err
	}
	sentDirty := cfg.Dirty
	doc, err := relay.BuildPolicyFor(cfg.Fleet, plan.owners, plan.peers, plan.epoch)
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
	cfg.Epoch = max(cfg.Epoch, plan.epoch)
	cfg.Owners = plan.owners
	cfg.Peers = plan.peers
	retainUnsentRelayPeers(s, &cfg, sentDirty, edit == nil)
	_, err = s.SaveRelaySettings(ctx, cfg)
	return results, err
}

// retainUnsentRelayPeers keeps local changes which were not in the signed
// policy. In particular, pairing may finish after the snapshot omitted a
// pending peer but before the acknowledgement arrives.
func retainUnsentRelayPeers(s *storage.Store, cfg *storage.RelaySettings, sentDirty map[string]string, automatic bool) {
	waiting := map[string]string{}
	for pid, class := range cfg.Dirty {
		sent := cfg.Peers[pid]
		if sent == class || (class == "off" && sent == "") {
			continue
		}
		peer, err := s.Peer(pid)
		awaitingPair := class != "off" && err == nil &&
			(peer.Status == "pending" || automatic && peer.Status == "paired" && sent == "")
		if !awaitingPair && sentDirty[pid] == class {
			continue
		}
		waiting[pid] = class
		if class == "off" {
			delete(cfg.Peers, pid)
		} else {
			cfg.Peers[pid] = class
		}
	}
	cfg.Dirty = waiting
}

// refreshRelayCache copies the owners and approvals the relays hold into the saved
// settings, so this device shows what other owners changed. It never pushes.
func refreshRelayCache(ctx context.Context, s *storage.Store, id *auth.Identity) (storage.RelaySettings, error) {
	cfg, err := s.RelaySettings(ctx)
	if err != nil || !cfg.IsOwner(id.ID) {
		return cfg, err
	}
	c, _, err := relayClient(s, id)
	if err != nil {
		return cfg, err
	}
	st, errs := c.PolicyState(ctx)
	if len(errs) == len(c.Relays) || st.Epoch == 0 {
		return cfg, nil
	}
	if len(st.Owners) > 0 {
		cfg.Owners = st.Owners
	}
	peers := st.Classes()
	for pid, class := range cfg.Dirty {
		if class == "off" {
			delete(peers, pid)
		} else {
			peers[pid] = class
		}
	}
	cfg.Peers = peers
	cfg.Epoch = max(cfg.Epoch, st.Epoch)
	return s.SaveRelaySettings(ctx, cfg)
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
	if cfg.IsOwner(id.ID) {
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
	relays := make([]storage.RelayEndpoint, 0, len(inv.Relays))
	for _, r := range inv.Relays {
		relays = append(relays, storage.RelayEndpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
	}
	_, err := s.JoinRelayFleet(ctx, inv.Fleet, relays, true)
	if errors.Is(err, storage.ErrOtherRelayFleet) {
		if cfg, e := s.RelaySettings(ctx); e == nil {
			return fmt.Errorf("this device already uses relays of owner %s", short(cfg.Fleet))
		}
	}
	return err
}

// offerRelays gives this owner's relays to a connected device that the owner approved
// for relays and that reports none (it paired outside a relay invitation). It returns
// the device's answer, or "" when nothing was offered.
func offerRelays(ctx context.Context, s *storage.Store, id *auth.Identity, cl *client.Client, dev protocol.Device, force bool) (string, error) {
	if !slices.Contains(dev.Features, protocol.RelayOfferFeature) {
		return "", nil
	}
	if !force && (dev.Capabilities == nil || dev.Capabilities.RelayFleet != "") {
		return "", nil
	}
	cfg, err := s.RelaySettings(ctx)
	if err != nil || !cfg.Enabled || cfg.Fleet != id.ID || len(cfg.Relays) == 0 {
		return "", err
	}
	if class := cfg.Peers[dev.ID]; class != "trusted" && class != "limited" {
		return "", nil
	}
	offer := protocol.RelayOffer{Fleet: cfg.Fleet}
	for _, r := range cfg.Relays {
		offer.Relays = append(offer.Relays, protocol.RelayEndpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
	}
	res, err := cl.OfferRelays(ctx, offer)
	return res.Status, err
}

// addInvitationRelay gives an owner's invitation the relays and a join pass, and records
// which relay class the paired device will get.
func addInvitationRelay(ctx context.Context, s *storage.Store, id *auth.Identity, inv *protocol.Invitation, class string) error {
	cfg, err := s.RelaySettings(ctx)
	if err != nil || !cfg.Enabled || !cfg.IsOwner(id.ID) || len(cfg.Relays) == 0 {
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
	ri := &protocol.RelayInvite{Fleet: cfg.Fleet, Grant: doc, GrantSig: sig}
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
	if inv.Relay == nil || inv.Relay.Fleet == "" {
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
		return output(map[string]any{"added": info.Name, "relay_version": info.Version, "settings": cfg, "owner": cfg.IsOwner(id.ID)})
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
		return output(map[string]any{"device": id.ID, "owner": cfg.IsOwner(id.ID), "owners": cfg.OwnerList(), "settings": cfg})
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
		status := map[string]any{"device": id.ID, "settings": cfg, "owner": cfg.IsOwner(id.ID), "owners": cfg.OwnerList()}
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
		before, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		out := map[string]any{"settings": cfg}
		if a[1] == "setup" {
			res, perr := pushRelayPolicy(ctx, s, id)
			if perr != nil && relaysRefusedOwner(res) {
				// A refusal is final: keep nothing, so this device does not look like an owner.
				if _, e := s.SaveRelaySettings(ctx, before); e != nil {
					return e
				}
				return errors.New("the relay does not accept this device as its owner; join an existing fleet with relay add HOST, or ask a relay owner to add this device's ID")
			}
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
		if a[3] != "trusted" && a[3] != "limited" && a[3] != "off" {
			return errors.New("relay approve PEER trusted|limited|off")
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		if !cfg.IsOwner(id.ID) {
			return errors.New("only a relay owner device approves relay access")
		}
		peer, ok := matchAgentSSHPeer(s, a[2])
		if !ok {
			// A device removed earlier can still hold a class on the relays; "off" with its
			// full ID withdraws it.
			ref := strings.ToLower(a[2])
			if _, listed := cfg.Peers[ref]; a[3] != "off" || !listed {
				return errors.New("paired peer not found")
			}
			peer = storage.Peer{ID: ref, Name: short(ref)}
		}
		if cfg.IsOwner(peer.ID) {
			return errors.New("that device is a relay owner; use relay owner remove first")
		}
		if cfg.Dirty == nil {
			cfg.Dirty = map[string]string{}
		}
		cfg.Dirty[peer.ID] = a[3]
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
	case "owners":
		cfg, err := refreshRelayCache(ctx, s, id)
		if err != nil {
			return err
		}
		return output(map[string]any{"device": id.ID, "owner": cfg.IsOwner(id.ID), "owners": cfg.OwnerList(), "fleet": cfg.Fleet})
	case "owner":
		return relayOwnerCommand(ctx, s, id, a[2:])
	case "push":
		res, err := pushRelayPolicy(ctx, s, id)
		if err != nil {
			return fmt.Errorf("%w (%v)", err, res)
		}
		return output(map[string]any{"policy": res})
	case "doze":
		// relay doze on|off [IDLE_SECONDS]: wake on demand (relay_doze.go).
		if len(a) < 3 || len(a) > 4 || (a[2] != "on" && a[2] != "off") {
			return errors.New("relay doze on|off [IDLE_SECONDS]")
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		cfg.Doze = a[2] == "on"
		if len(a) == 4 {
			if cfg.DozeIdle, err = strconv.Atoi(a[3]); err != nil {
				return errors.New("IDLE_SECONDS must be a number")
			}
		}
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		return output(map[string]any{"doze": cfg.Doze, "idle_seconds": int(dozeIdle(cfg).Seconds()), "push_registered": readPushToken(stateDir) != ""})
	case "push-token":
		// relay push-token TOKEN | --clear: the token relays use to wake this device.
		if len(a) != 3 {
			return errors.New("relay push-token TOKEN|--clear")
		}
		token := a[2]
		if token == "--clear" {
			token = ""
		}
		if err := writePushToken(stateDir, token); err != nil {
			return err
		}
		return output(map[string]any{"push_registered": token != ""})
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
			if _, err := io.WriteString(conn, "GET /v1/device HTTP/1.1\r\nHost: "+relay.EndpointHost+"\r\nX-Covey-Version: 1\r\n\r\n"); err != nil {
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

// relayOwnerCommand makes another device a relay owner, or removes one. Any owner may do
// either. A device cannot be an owner while it is paired with this one: two owners never
// pair with each other, so an owner sees every device on the relay but not each other's
// files, terminals or desktops.
func relayOwnerCommand(ctx context.Context, s *storage.Store, id *auth.Identity, a []string) error {
	if len(a) != 2 || (a[0] != "add" && a[0] != "remove") {
		return errors.New("relay owner add DEVICE_ID | remove DEVICE_ID")
	}
	target := strings.ToLower(strings.TrimSpace(a[1]))
	if len(target) != 64 {
		return errors.New("a relay owner is named by its full 64-character device ID")
	}
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return err
	}
	if !cfg.IsOwner(id.ID) {
		return errors.New("only a relay owner can add or remove owners")
	}
	add := a[0] == "add"
	if add {
		if cfg.IsOwner(target) {
			return errors.New("that device is already a relay owner")
		}
		if p, e := s.Peer(target); e == nil && (p.Status == "paired" || p.Status == "pending") {
			return fmt.Errorf("%s is paired with this device; owners cannot pair with each other. Remove the pairing first", p.Name)
		}
	} else if !cfg.IsOwner(target) {
		return errors.New("that device is not a relay owner")
	}
	res, err := pushRelayPolicyWith(ctx, s, id, func(owners *[]string, peers map[string]string) error {
		if add {
			if len(*owners) >= storage.MaxRelayOwners {
				return errors.New("too many relay owners")
			}
			*owners = append(*owners, target)
			delete(peers, target)
			return nil
		}
		next := (*owners)[:0:0]
		for _, o := range *owners {
			if o != target {
				next = append(next, o)
			}
		}
		if len(next) == 0 {
			return errors.New("the last relay owner cannot be removed")
		}
		*owners = next
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w (%v)", err, res)
	}
	cfg, err = s.RelaySettings(ctx)
	if err != nil {
		return err
	}
	return output(map[string]any{"owners": cfg.OwnerList(), "owner": cfg.IsOwner(id.ID), "policy": res})
}
