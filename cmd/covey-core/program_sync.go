//go:build !slim || sync

// Commands of the Folder sync add-on.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/synccontrol"
	"covey/internal/transport"
	"covey/protocol"
	"errors"
	"slices"
	"sync"
)

func init() {
	builtIn["sync"] = true
	var manager *synccontrol.Manager
	var once sync.Once
	agentServices["sync"] = agentService{
		serve: func(e *agentEnv, srv *server.Server) {
			if *e.flags.disableFolderSync {
				return
			}
			once.Do(func() { manager = synccontrol.New(e.ctx, e.state, e.store, e.providers()) })
			srv.Sync = manager
		},
		busy: func() bool { return manager != nil && manager.Working() },
	}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return runSyncthing(a[1:], *g.state, *g.iface, *g.cidr, *g.syncApproved)
	}, "syncthing")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return runProject(a[1:], *g.state, s, id, *g.iface, *g.cidr, *g.endpoint, *g.syncApproved)
	}, "project")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return localSyncControl(*g.state, s, a, *g.syncApproved)
	}, "sync-local")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return delegatedSyncControl(*g.state, s, a)
	}, "sync-worker")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return stopOwnedSync(*g.state, s, a)
	}, "sync-owner-stop")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return localSyncPairs(s, a)
	}, "sync-pairs")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if len(a) != 3 || a[2] != "-" {
			return errors.New("invalid sync control request")
		}
		if !slices.Contains(c.verifiedDevice.Features, protocol.SyncControlFeature) {
			return errors.New("update Covey on this endpoint to enable GUI folder sync")
		}
		request, e := readSyncControl()
		if e != nil {
			return e
		}
		result, e := cl.SyncControl(ctx, request)
		if e != nil {
			return e
		}
		return output(result)
	}, "sync-control")
}
