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

// relaySettingsPoll is how often the agent re-reads relay settings.
const relaySettingsPoll = 10 * time.Second

// runRelayListener serves the agent API on covey-relay streams while relay settings are
// enabled. Settings are re-read every few seconds, so enabling, disabling or changing
// relays needs no agent restart.
func runRelayListener(ctx context.Context, stateDir string, s *storage.Store, id *auth.Identity, newSrv func() *server.Server) {
	runRelayListenerEvery(ctx, stateDir, s, id, newSrv, relaySettingsPoll)
}

func runRelayListenerEvery(ctx context.Context, stateDir string, s *storage.Store, id *auth.Identity, newSrv func() *server.Server, poll time.Duration) {
	var (
		current string
		stop    context.CancelFunc
		ln      *relay.Listener
		pushed  = "\x00" // digest of the last pushed owner policy; forces one push at start
		pushErr string
	)
	// syncPolicy (owner only) pushes the signed policy when approvals, pairings or
	// revocations change, or when a relay reconnects holding an older policy.
	syncPolicy := func(cfg storage.RelaySettings) {
		if ln == nil || cfg.Fleet != id.ID {
			return
		}
		_, digest := desiredRelayPeers(cfg, s)
		stale := false
		for _, e := range ln.PolicyEpochs() {
			stale = stale || e < cfg.Epoch
		}
		if digest == pushed && !stale {
			return
		}
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if res, err := pushRelayPolicy(pctx, s, id); err != nil {
			pushErr = fmt.Sprintf("%v %v", err, res)
			return
		}
		pushErr = ""
		pushed = digest
		if latest, err := s.RelaySettings(ctx); err == nil {
			ln.MarkPolicy(latest.Epoch)
		}
	}
	statusPath := filepath.Join(stateDir, relayStatusFile)
	writeStatus := func() {
		st := map[string]any{"listening": ln != nil, "checked_utc": time.Now().UTC().Format(time.RFC3339)}
		if ln != nil {
			st["relays"] = ln.Status()
		}
		if pushErr != "" {
			st["policy_error"] = pushErr
		}
		b, _ := json.Marshal(st)
		tmp := statusPath + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, statusPath)
		}
	}
	check := func() {
		key := ""
		cfg, cfgErr := s.RelaySettings(ctx)
		if err := cfgErr; err == nil && cfg.Enabled {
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
		if cfgErr == nil {
			syncPolicy(cfg)
		}
		writeStatus()
	}
	check()
	t := time.NewTicker(poll)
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
