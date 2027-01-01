//go:build !slim || agents || mcp

// The Agents add-on in the background agent: the chat manager and its private socket while the add-on is on, alerts to and from paired devices, and what a chat's agent may do on the device that operates it.
package main

import (
	"context"
	"covey/internal/agentchat"
	"covey/internal/browserhost"
	"covey/internal/client"
	"covey/internal/ring"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/toolupdate"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
)

type activeChats struct {
	manager *agentchat.Manager
	handler http.Handler
	tools   *toolupdate.Manager
}

type agentsService struct {
	active  atomic.Pointer[activeChats]
	exposed *exposer
}

// newAgentsService is the add-on's part of the background agent (program_agents.go registers it).
func newAgentsService() agentService {
	a := &agentsService{exposed: newExposer()}
	return agentService{serve: a.serve, start: a.start}
}

func (a *agentsService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	current := a.active.Load()
	if current == nil {
		http.NotFound(w, r)
		return
	}
	current.handler.ServeHTTP(w, r)
}

func (a *agentsService) serve(e *agentEnv, srv *server.Server) {
	srv.Operate = operateHooks(e.state, e.grants(), a.exposed)
	if !directAgent() {
		srv.Chat = a
	}
	srv.Alerts = receiveAlert(e.state)
	srv.Agents = agentWatch(e.state)
}

func (a *agentsService) start(e *agentEnv) func() {
	a.exposed.dial = func(ctx context.Context, peer string) (net.Conn, error) {
		iface, cidr := e.route()
		conn, _, err := dialAgentStream(ctx, client.DialAgentSSH, e.store, e.id, peer, e.state, iface, cidr, "", "auto", "auto", false, "", "")
		return conn, err
	}
	go runAlertOutbox(e.ctx, e.state, e.store, e.id, e.route)
	go browserhost.StopWhenIdle(e.ctx, e.state)
	if directAgent() {
		return nil // chats belong to the main agent
	}
	key := startDeviceKey()
	onLANChange(func(liveLAN) {
		if current := a.active.Load(); current != nil && e.store.ModuleEnabled("agents.host") {
			current.tools.TriggerLANSync()
		}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		superviseModule(e.ctx, e.store, func() bool { return e.store.ModuleEnabled("agents") }, func() bool {
			current := a.active.Load()
			return current != nil && current.manager.HasWorking()
		}, func(ctx context.Context) <-chan struct{} {
			mgr := newChatManager(e.state)
			mgr.DeviceKey = key
			return a.run(ctx, e, mgr)
		})
	}()
	return func() { <-done }
}

// run serves chats until ctx ends and closes the returned channel once they stopped.
func (a *agentsService) run(ctx context.Context, e *agentEnv, mgr *agentchat.Manager) <-chan struct{} {
	s, id, state := e.store, e.id, e.state
	mgr.ProviderEnabled = s.ModuleEnabled
	mgr.ModelLists = func() bool { return s.ModuleEnabled("agents.host") }
	tools := newToolUpdater(state, mgr)
	handler := tools.Mount(mgr.Handler())
	dial := newAlertDialer(s, id, state, e.route)
	mgr.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		return peerJSON(ctx, dial, peer, method, path, in, out)
	}
	projectDial := newPeerDialer(s, id, state, e.route, "lan", "")
	mgr.ProjectRequest = func(ctx context.Context, peer, method, path string, body io.Reader) (*http.Response, error) {
		return peerProjectRequest(ctx, projectDial, peer, method, path, body)
	}
	mgr.PeerName = func(peer string) string {
		if p, err := s.Peer(peer); err == nil {
			return p.Name
		}
		return ""
	}
	mgr.DeviceID = func() string { return id.ID }
	mgr.DeviceName = func() string { return id.Name }
	mgr.PeerOS = peerOSCache(dial)
	mgr.LocalRing = func(ctx context.Context, mode, message string) error {
		return receiveRing(state)(ctx, ring.Event{Mode: mode, Message: message, From: "An agent chat", FromID: id.ID})
	}
	mgr.LocalOpen = desktopOpener()
	mgr.PeerKnownOS = func(peer string) string { return s.LastPeerContact(peer).OS }
	mgr.PeerKind = s.PeerKind
	mgr.PeerIDs = func() []string { return pairedIDs(s) }
	upgrade := func(ctx context.Context, peer string, keep func() bool) bool {
		return waitForDirect(ctx, s, id, peer, state, e.route, keep)
	}
	tools.Peers = lanPeers{store: s, dial: newPeerDialer(s, id, state, e.route, "lan", "")}
	a.active.Store(&activeChats{mgr, handler, tools})
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer a.active.Store(nil)
		defer agentActivity.setBusyCheck(nil)
		var services sync.WaitGroup
		services.Go(func() {
			if s.ModuleEnabled("mcp") {
				if err := mgr.ServersOnDemand(ctx); err != nil {
					fmt.Fprintln(os.Stderr, "MCP servers on demand:", err)
				}
			}
		})
		services.Go(func() {
			runChatSocket(ctx, state, handler, s, newRoutedPeerDialer(s, id, state, e.route, "", ""), upgrade, operatorGrantFor(e.grants(), mgr))
		})
		services.Go(func() {
			superviseModule(ctx, s, func() bool { return s.ModuleEnabled("agents.host") }, nil, func(ctx context.Context) <-chan struct{} {
				done := make(chan struct{})
				go func() {
					defer close(done)
					env := mgr.Launcher.Environ()
					statuslinePath = envValueOf(env, "PATH")
					ensureStatuslinesIn(state, envValueOf(env, "HOME"))
					tools.Run(ctx)
				}()
				return done
			})
		})
		mgr.Run(ctx)
		services.Wait()
	}()
	return done
}

func pairedIDs(s *storage.Store) []string {
	list, err := s.Peers()
	if err != nil {
		return nil
	}
	var ids []string
	for _, p := range list {
		if p.Status == "paired" {
			ids = append(ids, p.ID)
		}
	}
	return ids
}
