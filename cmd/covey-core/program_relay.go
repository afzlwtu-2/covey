//go:build !slim || relay

// The Relay link and relay hosting: reaching devices through the owner's relays, waking sleeping phones by push, running a relay for others, and the `relay` commands.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/links"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/relay"
	"covey/protocol"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// relayTransport adds which devices are connected to the relays now.
type relayTransport struct{ *relay.Provider }

func (p relayTransport) Online(ctx context.Context, peer string) bool {
	return p.Client != nil && relayPeerOnline(ctx, p.Client, peer)
}

func init() {
	builtIn[relayLink] = true
	relayInvite, relayPair = signRelayInvitation, pairOverRelay
	relayAdd = func(ctx context.Context, s *storage.Store, id *auth.Identity, host string) error {
		_, _, err := addRelayHost(ctx, s, id, host, "")
		return err
	}
	linkParts[relayLink] = linkPart{
		open: func(_ context.Context, c linkCall) (transport.Provider, error) {
			p, ok := relayProvider(c.store, c.id)
			if !ok {
				return nil, errors.New("covey-relay is not set up on this device")
			}
			return p, nil
		},
		status: func(_ context.Context, c linkCall) links.Reply {
			if !relayReady(c.store) {
				return links.Reply{State: links.Off, Detail: "No relay is set up"}
			}
			return links.Reply{State: links.Running}
		},
	}
	agentServices[relayLink] = agentService{start: startRelay}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return relayCommand(s, id, *g.state, a)
	}, "relay")
	addLocal(func(_ *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		var inv protocol.Invitation
		if len(a) != 2 || json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&inv) != nil {
			return errors.New("relay-invitation CLASS (Covey runs this)")
		}
		if err := signRelayInvitation(context.Background(), s, id, &inv, a[1]); err != nil {
			return err
		}
		return output(inv)
	}, "relay-invitation")
	addLocal(func(_ *cliFlags, s *storage.Store, id *auth.Identity, _ []string) error {
		var inv protocol.Invitation
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&inv); err != nil {
			return errors.New("relay-pair (Covey runs this)")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		status, err := pairOverRelay(ctx, s, id, inv)
		if err != nil {
			return err
		}
		return output(status)
	}, "relay-pair")
	addEarly(func(_ *cliFlags, a []string) error { return runPushGateway(a[1:]) }, "push-gateway")
	addEarly(func(_ *cliFlags, a []string) error { relayServeMain(a[1:]); return nil }, "relay-serve")
}

// startRelay connects to the relays, and serves one, while the add-on is on.
func startRelay(e *agentEnv) func() {
	var wg sync.WaitGroup
	wg.Go(func() {
		superviseModule(e.ctx, e.store, func() bool { return e.store.ModuleEnabled(relayLink) }, nil, func(ctx context.Context) <-chan struct{} {
			done := make(chan struct{})
			var parts sync.WaitGroup
			f := e.flags
			if *f.relayName != "" && !directAgent() {
				parts.Go(func() {
					runEmbeddedRelay(ctx, embeddedRelay{name: *f.relayName, fleets: f.relayFleets, listen: *f.relayListen,
						state: *f.relayState, pushGateway: *f.relayPushGateway, pushClient: *f.relayPushClient})
				})
			}
			parts.Go(func() {
				runRelayListener(ctx, e.state, e.store, e.id, e.deliverAll)
				_ = os.Remove(filepath.Join(e.state, relayStatusFile))
			})
			go func() { parts.Wait(); close(done) }()
			return done
		})
	})
	return wg.Wait
}

// deliverAll hands every connection of ln to Covey until ctx ends.
func (e *agentEnv) deliverAll(ctx context.Context, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { c.Close() })
		go e.deliver(&relayStream{Conn: c, stop: stop}, links.Incoming{Link: relayLink})
	}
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

// relayStream ends with the relay connection it came over.
type relayStream struct {
	net.Conn
	stop func() bool
}

func (c *relayStream) Close() error {
	c.stop()
	return c.Conn.Close()
}

// Unwrap lets netstats find the meter underneath.
func (c *relayStream) Unwrap() net.Conn { return c.Conn }
