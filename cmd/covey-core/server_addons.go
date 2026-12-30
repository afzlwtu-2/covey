// Keeps the owner's Server Agents in step with this device's add-ons: turning one on or off here adds or removes its server part, also after the server was offline. `server-addons` shows and changes a server's services.
package main

import (
	"context"
	"covey/internal/client"
	"covey/internal/features"
	"covey/internal/storage"
	"covey/protocol"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"
)

const (
	serverAddonsOffline = "offline"
	serverAddonsDenied  = "denied"
)

// Set by tests.
var (
	serverAddonsSettle  = time.Second
	serverAddonsRetries = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
)

// notePeerKind records what kind of device a peer says it is. The agent is told about a new
// Server Agent, or one that is back while this device's list still waits for it.
func notePeerKind(s *storage.Store, state, peer, kind string) {
	was := s.PeerKind(peer)
	s.RecordPeerKind(peer, kind)
	if kind != protocol.DeviceKindServer {
		return
	}
	if sent, _ := s.ServerSent(peer); was != kind || sent.Problem == serverAddonsOffline {
		touchAgentWake(state, agentWakeModules)
	}
}

// followServerAddons runs in the agent until ctx ends.
func followServerAddons(ctx context.Context, state string, s *storage.Store, dial alertPeerDialer) {
	// Pairing and access changes; at start and after these the list is sent again even when it
	// was already delivered, because the server may have forgotten this device in between.
	trust := watchDir(ctx, agentWakeDir(state, agentWakeRelay))
	again, retry := true, 0
	for ctx.Err() == nil {
		changed := s.ModulesChanged()
		var due <-chan time.Time
		if sendServerAddons(ctx, state, s, dial, again) {
			due = time.After(serverAddonsRetries[min(retry, len(serverAddonsRetries)-1)])
			retry++
		} else {
			retry = 0
		}
		again = false
		select {
		case <-ctx.Done():
			return
		case <-changed:
			retry = 0
		case _, ok := <-trust:
			if !ok {
				return
			}
			again = true
		case <-due:
			continue
		}
		// Several switches in a row become one message.
		select {
		case <-ctx.Done():
		case <-time.After(serverAddonsSettle):
		}
	}
}

// sendServerAddons tells each paired Server Agent this device's add-ons and reports whether one
// still has to hear about a change.
func sendServerAddons(ctx context.Context, state string, s *storage.Store, dial alertPeerDialer, again bool) (waiting bool) {
	if role, _ := agentRole(state); role == "cloud" || role == "server" {
		// A server follows its devices: one that is no longer paired needs nothing.
		if _, _, err := s.UpdateServerNeeds(storage.ServerNeedsUpdate{}); err != nil {
			fmt.Fprintln(os.Stderr, "server add-ons:", err)
		}
		return false
	}
	inv, err := s.Modules()
	peers, perr := s.Peers()
	if err != nil || perr != nil || !s.ModulesChosen() {
		return false // never report "nothing" because the list could not be read
	}
	wants := features.NeedServer(inv.Enabled)
	for _, p := range peers {
		sent, known := s.ServerSent(p.ID)
		if p.Status != "paired" || s.PeerKind(p.ID) != protocol.DeviceKindServer {
			if known {
				_ = s.SetServerSent(p.ID, nil)
			}
			continue
		}
		delivered := known && sent.Problem == "" && slices.Equal(sent.Addons, wants)
		if delivered && !again {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 25*time.Second)
		err := peerJSON(c, dial, p.ID, http.MethodPost, protocol.ServerAddonsPath, protocol.ServerAddonsRequest{Wants: &wants}, nil)
		cancel()
		var refused *peerAPIError
		next := storage.ServerSent{Addons: wants}
		switch {
		case err == nil:
		case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
			// An earlier Covey, which has every service on, or no longer a Server Agent.
		case delivered:
			continue // only a repeat: the server has the list
		case errors.As(err, &refused) && refused.Status == http.StatusForbidden:
			// Only the owner can change this: tried again at the next change or start, or when
			// they open Add-ons.
			next = storage.ServerSent{Addons: sent.Addons, Problem: serverAddonsDenied}
		default:
			next = storage.ServerSent{Addons: sent.Addons, Problem: serverAddonsOffline}
			waiting = true
		}
		if err := s.SetServerSent(p.ID, &next); err != nil {
			fmt.Fprintln(os.Stderr, "server add-ons:", err)
		}
	}
	return waiting
}

// serverAddonsList shows the paired Server Agents and whether they have this device's list.
// `retry` also asks the agent to deliver one that is waiting.
func serverAddonsList(state string, s *storage.Store, retry bool) error {
	if retry {
		touchAgentWake(state, agentWakeModules)
	}
	type entry struct {
		Peer    string `json:"peer"`
		Name    string `json:"name"`
		Problem string `json:"problem,omitempty"`
	}
	peers, err := s.Peers()
	if err != nil {
		return err
	}
	out := []entry{}
	for _, p := range peers {
		if p.Status == "paired" && s.PeerKind(p.ID) == protocol.DeviceKindServer {
			sent, _ := s.ServerSent(p.ID)
			name := p.Alias
			if name == "" {
				name = protocol.DeviceDisplayName(p.Name)
			}
			out = append(out, entry{p.ID, name, sent.Problem})
		}
	}
	return output(map[string]any{"servers": out})
}

// serverAddonsCommand shows or changes one server's services.
func serverAddonsCommand(ctx context.Context, cl *client.Client, a []string) error {
	var out protocol.ServerAddons
	var err error
	switch {
	case len(a) == 2:
		err = cl.JSON(ctx, protocol.ServerAddonsPath, nil, &out)
	case len(a) > 3 && a[2] == "on":
		err = cl.PostJSON(ctx, protocol.ServerAddonsPath, protocol.ServerAddonsRequest{On: a[3:]}, &out)
	case len(a) > 3 && a[2] == "off":
		err = cl.PostJSON(ctx, protocol.ServerAddonsPath, protocol.ServerAddonsRequest{Off: a[3:]}, &out)
	default:
		return errors.New("server-addons [retry | PEER [on|off ID...]]")
	}
	if err != nil {
		return err
	}
	return output(out)
}
