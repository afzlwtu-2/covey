//go:build !slim || public

// Command of the Public shares add-on.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/publicshare"
	"covey/internal/storage"
)

func init() {
	builtIn["public"] = true
	agentServices["public"] = agentService{start: func(e *agentEnv) func() {
		if *e.flags.disablePublicShares {
			return nil
		}
		// One agent per state directory serves the owner's explicit HTTP/FTP shares.
		done := make(chan struct{})
		go func() {
			defer close(done)
			superviseModule(e.ctx, e.store, func() bool { return e.store.ModuleEnabled("public") }, nil, func(ctx context.Context) <-chan struct{} {
				done := make(chan struct{})
				go func() {
					defer close(done)
					publicshare.Run(ctx, e.state, e.lanAddresses)
				}()
				return done
			})
		}()
		return func() { <-done }
	}}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return publicShareCommand(*g.state, a)
	}, "public-share")
}
