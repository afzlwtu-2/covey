// Coding-agent CLI updates in the Covey agent: the updater with the agents' own environment, chats kept from updating their CLI, a LAN-only path to paired devices for copying newer installations, and its API mounted beside the chat API.
package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/netgw"
	"covey/internal/storage"
	"covey/internal/toolupdate"
)

// newToolUpdater creates the updater; it shares the chats' launcher environment and leaves a
// tool alone while a chat runs on it.
func newToolUpdater(state string, chats *agentchat.Manager) *toolupdate.Manager {
	l := chats.Launcher
	tu := toolupdate.New(state, l.Environ, l.Shell)
	tu.Busy = func(tool string) bool {
		for _, s := range chats.List() {
			if s.Live && (s.Provider == tool || strings.HasPrefix(s.Provider, tool+"-")) {
				return true
			}
		}
		return false
	}
	return tu
}

// lanPeers reaches paired devices over direct LAN connections only: copies of large
// installations never go over the relay or the internet.
type lanPeers struct {
	store *storage.Store
	dial  alertPeerDialer
	// learn finds a peer's current LAN address another way (its device record over the relay,
	// a few hundred bytes) when its known ones fail: an agent listens on a new port after a
	// restart, and a phone that is the hotspot does not hear the others' LAN announcements.
	learn func(peerID string)
}

func (p lanPeers) Peers() []toolupdate.Peer {
	list, err := p.store.Peers()
	if err != nil {
		return nil
	}
	var out []toolupdate.Peer
	for _, peer := range list {
		if peer.Status == "paired" {
			out = append(out, toolupdate.Peer{ID: peer.ID, Name: peer.Name})
		}
	}
	return out
}

func (p lanPeers) Client(peerID string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			ctx = netgw.WithFeature(ctx, "tools")
			conn, err := p.dial(ctx, peerID)
			if err == nil || p.learn == nil || ctx.Err() != nil || errors.Is(err, netgw.ErrBlocked) {
				return conn, err
			}
			p.learn(peerID)
			return p.dial(ctx, peerID)
		},
		ResponseHeaderTimeout: 10 * time.Minute, // a large bundle is built before it is sent
		DisableKeepAlives:     true,
	}}
}
