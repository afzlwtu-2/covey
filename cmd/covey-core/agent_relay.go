package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"covey/internal/auth"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport/relay"
)

const relayStatusFile = "relay-status.json"

// relaySettingsPoll is how often the agent re-reads relay settings.
const relaySettingsPoll = time.Minute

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
		if ln == nil {
			return
		}
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		// A device the relays name as an owner learns it here, so it can approve devices
		// and add or remove owners without any extra step.
		if !cfg.IsOwner(id.ID) {
			if owners := ln.Owners(); slices.Contains(owners, id.ID) {
				cfg.Owners = owners
				if _, err := s.SaveRelaySettings(ctx, cfg); err == nil {
					pushed = "\x00"
				}
			}
			return
		}
		digest := relayPeerDigest(cfg, s)
		stale, ahead := false, false
		for _, e := range ln.PolicyEpochs() {
			stale = stale || e < cfg.Epoch
			ahead = ahead || e > cfg.Epoch
		}
		if ahead {
			// Another owner pushed a newer policy: show it here, and keep what this
			// device changed since.
			if fresh, err := refreshRelayCache(pctx, s, id); err == nil {
				cfg = fresh
				digest = relayPeerDigest(cfg, s)
				if len(cfg.Dirty) == 0 {
					pushed = digest
				}
			}
		}
		if digest == pushed && !stale {
			return
		}
		if res, err := pushRelayPolicy(pctx, s, id); err != nil {
			pushErr = fmt.Sprintf("%v %v", err, res)
			return
		}
		pushErr = ""
		if latest, err := s.RelaySettings(ctx); err == nil {
			pushed = relayPeerDigest(latest, s)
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
	// Settings changed through the CLI wake the listener at once; the poll is a fallback.
	wake := watchDir(ctx, agentWakeDir(stateDir, agentWakeRelay))
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return
		case _, ok := <-wake:
			if !ok {
				wake = nil
				continue
			}
			time.Sleep(300 * time.Millisecond) // let the command finish its writes
			check()
		case <-t.C:
			check()
		}
	}
}
