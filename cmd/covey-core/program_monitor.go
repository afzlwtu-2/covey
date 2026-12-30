//go:build !slim || monitor

// Commands of the Monitoring add-on.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/storage"
	"covey/internal/sysstats"
	"covey/internal/transport"
)

func init() {
	builtIn["monitor"] = true
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return output(sysstats.New(*g.state).Get(context.Background(), sysstats.All))
	}, "monitor")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		var stats sysstats.Stats
		if err := cl.JSON(ctx, "/v1/monitor", nil, &stats); err != nil {
			return err
		}
		return output(stats)
	}, "monitor-peer")
}
