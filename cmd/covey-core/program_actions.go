//go:build !slim || actions

// Commands of the Device actions add-on.
package main

import (
	"context"
	"covey/internal/actions"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
	"errors"
	"slices"
)

func init() {
	builtIn["actions"] = true
	agentServices["actions"] = agentService{serve: func(e *agentEnv, srv *server.Server) {
		srv.Ring = receiveRing(e.state)
		if !*e.flags.disableActions {
			srv.ActionState = e.state
		}
	}}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return localAction(s, a)
	}, "action-inbox", "action-approve")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if !slices.Contains(c.verifiedDevice.Features, actions.Feature) {
			return errors.New("the peer does not offer approved agent actions")
		}
		return remoteAction(ctx, cl, a)
	}, "agent-actions", "action")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return ringCommand(s, *g.state, a, g.peerDialer(s, id))
	}, "ring")
}
