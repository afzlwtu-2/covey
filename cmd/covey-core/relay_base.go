// The part of relays every Covey keeps: the saved relay settings of its owner, offered to and taken over by paired devices, and asking the Relay add-on to pair through one.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/protocol"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
)

const (
	relayLink = "relay"
	// relayEndpoint stands in for an address: the relay is chosen from the relay settings.
	relayEndpoint = storage.RelayRouteEndpoint
)

// Set by the Relay add-on when it is built in.
var (
	relayInvite func(ctx context.Context, s *storage.Store, id *auth.Identity, inv *protocol.Invitation, class string) error
	relayAdd    func(ctx context.Context, s *storage.Store, id *auth.Identity, host string) error
	relayPair   func(ctx context.Context, s *storage.Store, id *auth.Identity, inv protocol.Invitation) (protocol.PairStatus, error)
)

// relayReady reports whether this device has relays to use.
func relayReady(s *storage.Store) bool {
	cfg, err := s.RelaySettings(context.Background())
	return err == nil && cfg.Enabled && cfg.Fleet != "" && len(cfg.Relays) > 0
}

// openRelay is the relay transport when relays are set up and the add-on is there.
func openRelay(ctx context.Context, state string, s *storage.Store, id *auth.Identity) (transport.Provider, bool) {
	if !relayReady(s) {
		return nil, false
	}
	p, err := openLink(ctx, relayLink, linkCall{state: state, store: s, id: id})
	return p, err == nil
}

func relayCandidate(peer string, p transport.Provider) transport.Candidate {
	return transport.Candidate{DeviceID: peer, Endpoint: relayEndpoint, Transport: relayLink, PathKind: "relay",
		Cost: p.NetworkCost(transport.Candidate{})}
}

// addInvitationRelay gives an owner's invitation the relays and a join pass, and records
// which relay class the paired device will get. Without relays it changes nothing.
func addInvitationRelay(ctx context.Context, state string, s *storage.Store, id *auth.Identity, inv *protocol.Invitation, class string) error {
	cfg, err := s.RelaySettings(ctx)
	if err != nil || !cfg.Enabled || !cfg.IsOwner(id.ID) || len(cfg.Relays) == 0 {
		return err
	}
	if relayInvite != nil {
		return relayInvite(ctx, s, id, inv, class)
	}
	if !linkOn(state, s, relayLink) {
		return nil
	}
	return programJSON(ctx, state, relayLink, inv, inv, "relay-invitation", class)
}

// pairViaRelay sends the pairing request through the inviter's relays. The invitation is the
// owner's own choice, so a device without the Relay add-on gets it now: no other way leads there.
func pairViaRelay(ctx context.Context, state string, s *storage.Store, id *auth.Identity, inv protocol.Invitation) (protocol.PairStatus, error) {
	var out protocol.PairStatus
	if inv.Relay == nil || inv.Relay.Fleet == "" {
		return out, errors.New("this invitation has no relay")
	}
	if relayPair != nil {
		out, err := relayPair(ctx, s, id, inv)
		if err == nil {
			err = joinRelays(ctx, state, s, inv.Relay)
		}
		return out, err
	}
	if err := ensurePackages(ctx, state, neededPackages([]string{relayLink}), stderrProgress(os.Stderr, stderrIsTerminal())); err != nil {
		return out, err
	}
	if err := programJSON(ctx, state, relayLink, inv, &out, "relay-pair"); err != nil {
		return out, err
	}
	return out, joinRelays(ctx, state, s, inv.Relay)
}

// joinRelays saves the owner's relays on a device that paired through an invitation.
func joinRelays(ctx context.Context, state string, s *storage.Store, inv *protocol.RelayInvite) error {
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
	if err == nil && !s.ModuleEnabled(relayLink) {
		// The agent downloads the add-on in the background.
		if _, err = s.ChangeModules([]string{relayLink}, true, false, 0); err == nil {
			touchAgentWake(state, agentWakeModules)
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

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// addRelays uses the relays an installation was given, with the add-on they need.
func addRelays(ctx context.Context, state string, s *storage.Store, id *auth.Identity, hosts []string) error {
	if relayAdd == nil {
		if err := ensurePackages(ctx, state, neededPackages([]string{relayLink}), stderrProgress(os.Stderr, stderrIsTerminal())); err != nil {
			return err
		}
		if _, err := s.ChangeModules([]string{relayLink}, true, false, 0); err != nil {
			return err
		}
		touchAgentWake(state, agentWakeModules)
	}
	for _, host := range hosts {
		var err error
		if relayAdd != nil {
			err = relayAdd(ctx, s, id, host)
		} else {
			var out json.RawMessage
			err = programJSON(ctx, state, relayLink, nil, &out, "relay", "add", host)
		}
		if err != nil {
			return fmt.Errorf("relay %s: %w", host, err)
		}
	}
	return nil
}
