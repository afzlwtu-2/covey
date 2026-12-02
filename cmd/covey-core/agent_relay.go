package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"devicebridge/internal/auth"
	"devicebridge/internal/server"
	"devicebridge/internal/storage"
	"devicebridge/internal/transport/relay"
)

const relayStatusFile = "relay-status.json"

// runRelayListener serves the agent API on covey-relay streams while relay settings are
// enabled. Settings are re-read every few seconds, so enabling, disabling or changing
// relays needs no agent restart.
func runRelayListener(ctx context.Context, stateDir string, s *storage.Store, id *auth.Identity, newSrv func() *server.Server) {
	var (
		current string
		stop    context.CancelFunc
		ln      *relay.Listener
	)
	statusPath := filepath.Join(stateDir, relayStatusFile)
	writeStatus := func() {
		st := map[string]any{"listening": ln != nil, "checked_utc": time.Now().UTC().Format(time.RFC3339)}
		if ln != nil {
			st["relays"] = ln.Status()
		}
		b, _ := json.Marshal(st)
		tmp := statusPath + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, statusPath)
		}
	}
	check := func() {
		key := ""
		if cfg, err := s.RelaySettings(ctx); err == nil && cfg.Enabled {
			if policy, perr := s.NetworkPolicy(ctx, nil); perr == nil && networkAllowsTransport(policy, relay.ID) {
				b, _ := json.Marshal([]any{cfg.Fleet, cfg.Relays})
				key = string(b)
			}
		}
		if key != current {
			if stop != nil {
				stop()
				stop, ln = nil, nil
			}
			current = key
			if key != "" {
				if c, _, err := relayClient(s, id); err == nil {
					lctx, cancel := context.WithCancel(ctx)
					stop, ln = cancel, c.Listen(lctx)
					l := ln
					go func() { _ = newSrv().Serve(lctx, l) }()
					fmt.Fprintf(os.Stderr, "{\"relay_listening\":%d}\n", len(c.Relays))
				} else {
					current = ""
				}
			}
		}
		writeStatus()
	}
	check()
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return
		case <-t.C:
			check()
		}
	}
}
