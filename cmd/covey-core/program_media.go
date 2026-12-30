//go:build !slim || media

// Command of the Media streaming add-on.
package main

import "context"

func init() {
	builtIn["media"] = true
	addPeer(func(ctx context.Context, g *cliFlags, c *command, peerID string, a []string) error {
		return c.runStreamServe(ctx, *g.state, peerID, a)
	}, "stream-serve")
}
