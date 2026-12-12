// Records the link each terminal, file or desktop command uses to reach a paired device, and the `link PEER` command that reads it back.
package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"covey/internal/peerlink"
	"covey/internal/transport"
)

// linkUse is the route a connection won, kept until the race between routes is decided.
type linkUse struct {
	cand    transport.Candidate
	refresh peerlink.Refresher
}

func (u linkUse) record(ctx context.Context, peer string) {
	if u.cand.Transport == "" {
		return
	}
	if r, ok := ctx.Value(linkRecorderKey{}).(*peerlink.Recorder); ok {
		r.Use(peer, u.cand, u.refresh)
		return
	}
	peerlink.Use(peer, u.cand, u.refresh)
}

type linkRecorderKey struct{}

// withLinkRecorder makes the connections dialed with ctx record their route on r instead of
// the process recorder (the agent's chat proxy keeps its own, as service "chat").
func withLinkRecorder(ctx context.Context, r *peerlink.Recorder) context.Context {
	return context.WithValue(ctx, linkRecorderKey{}, r)
}

// recordConnectLink records the route command.connect verified; Tailscale paths are re-read
// while the process runs so a move from DERP to direct shows up.
func (c *command) recordConnectLink(peer string, v transport.Candidate) {
	var refresh peerlink.Refresher
	if c.overlay != nil && peerlink.NormalizeTransport(v.Transport) == "tailnet" {
		refresh = c.overlay.Probe
	}
	peerlink.Use(peer, v, refresh)
}

// linkCommand prints the links this device last used to reach a peer, by service:
// `link PEER` → {"files": {...}, "ssh": {...}}.
func linkCommand(stateDir string, peerID string) error {
	peerID = strings.ToLower(strings.TrimSpace(peerID))
	if peerID == "" {
		return errors.New("link PEER")
	}
	links, err := peerlink.Read(stateDir, peerID, time.Now())
	if err != nil {
		return err
	}
	return output(links)
}
