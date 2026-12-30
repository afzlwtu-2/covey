//go:build !slim || relay

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"covey/internal/auth"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"covey/internal/transport/relay"
)

const relayStatusFile = "relay-status.json"

// relaySettingsPoll is how often the agent re-reads relay settings.
const relaySettingsPoll = time.Minute

// runRelayListener serves the agent API on covey-relay streams while relay settings are
// enabled. Settings are re-read when the CLI changes them (and every minute), so enabling,
// disabling or changing relays needs no agent restart. In wake-on-demand mode the listener
// runs only while it is used (see relay_doze.go).
func runRelayListener(ctx context.Context, stateDir string, s *storage.Store, id *auth.Identity, serve func(context.Context, net.Listener)) {
	runRelayListenerEvery(ctx, stateDir, s, id, serve, relaySettingsPoll)
}

func runRelayListenerEvery(ctx context.Context, stateDir string, s *storage.Store, id *auth.Identity, serve func(context.Context, net.Listener), poll time.Duration) {
	var (
		current string
		stop    context.CancelFunc
		ln      *relay.Listener
		pushed  = "\x00" // digest of the last pushed owner policy; forces one push at start
		pushErr string
		// Wake on demand: the push options a relay announced, when the device may doze next,
		// and whether it is dozing now.
		pushCfg    json.RawMessage
		awakeUntil time.Time
		dozing     bool
		wantDoze   bool
		wasAwake   bool
		wasBusy    bool
		activity   = agentActivity
		dozeTimer  = time.NewTimer(time.Hour)
		busyTimer  = time.NewTimer(time.Hour)
	)
	dozeTimer.Stop()
	defer dozeTimer.Stop()
	busyTimer.Stop()
	defer busyTimer.Stop()
	reportBusy := func() {
		if selfexe.Program != "" {
			return // the agent reports for all of Covey
		}
		busy := activity.busyNow()
		if busy != wasBusy {
			wasBusy = busy
			fmt.Fprintf(os.Stderr, "{\"agent_busy\":%t}\n", busy)
		}
		busyTimer.Stop()
		if busy {
			busyTimer.Reset(3 * time.Second)
		}
	}
	stayAwake := func(cfg storage.RelaySettings) {
		if until := time.Now().Add(dozeIdle(cfg)); until.After(awakeUntil) {
			awakeUntil = until
		}
	}
	if cfg, err := s.RelaySettings(ctx); err == nil {
		stayAwake(cfg) // a device that just started stays reachable for a while
	}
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
		// Only acknowledge the snapshot which triggered this push. Pairing
		// approval can change while the relay request is in flight.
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
		if len(pushCfg) > 0 {
			st["push"] = pushCfg
		}
		st["push_registered"] = readPushToken(stateDir) != ""
		st["wake_on_demand"] = wantDoze
		st["dozing"] = dozing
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
		token := readPushToken(stateDir)
		cfg, cfgErr := s.RelaySettings(ctx)
		if ln != nil {
			if p := ln.PushConfig(); len(p) > 0 {
				pushCfg = p
			}
		}
		// Doze only when a relay can wake this device and it has a token to be woken with.
		wantDoze = cfgErr == nil && cfg.Enabled && cfg.Doze && token != "" && len(pushCfg) > 0
		wasDozing := dozing
		dozing = false
		if wantDoze {
			if busy := activity.busyUntil(dozeIdle(cfg)); busy.After(awakeUntil) {
				awakeUntil = busy
			}
			dozing = !time.Now().Before(awakeUntil)
		}
		if err := cfgErr; err == nil && cfg.Enabled && !dozing {
			if policy, perr := s.NetworkPolicy(ctx, nil); perr == nil && networkAllowsTransport(policy, relay.ID) {
				// The token is part of the key: a new token reconnects, which registers it.
				b, _ := json.Marshal([]any{cfg.Fleet, cfg.Relays, token})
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
					c.PushToken = token
					// The Android app keeps the CPU awake after a push wake until this line.
					c.OnConnected = func(name string) { fmt.Fprintf(os.Stderr, "{\"relay_connected\":%q}\n", name) }
					lctx, cancel := context.WithCancel(ctx)
					stop, ln = cancel, c.Listen(lctx)
					l := ln
					go serve(lctx, l)
					fmt.Fprintf(os.Stderr, "{\"relay_listening\":%d}\n", len(c.Relays))
				} else {
					current = ""
				}
			}
		}
		// The Android app pauses app Tailscale and WireGuard while the agent dozes.
		if dozing != wasDozing {
			fmt.Fprintf(os.Stderr, "{\"relay_dozing\":%t}\n", dozing)
		}
		// While wake on demand has the device awake the Android app holds the CPU, so the
		// work that woke it is not frozen by Doze before the idle time runs out.
		if awake := wantDoze && !dozing; awake != wasAwake {
			wasAwake = awake
			fmt.Fprintf(os.Stderr, "{\"relay_awake\":%t}\n", awake)
		}
		if cfgErr == nil {
			syncPolicy(cfg)
		}
		reportBusy()
		writeStatus()
		dozeTimer.Stop()
		if wantDoze && !dozing {
			dozeTimer.Reset(time.Until(awakeUntil) + 100*time.Millisecond)
		}
	}
	check()
	// Settings changed through the CLI wake the listener at once; the poll is a fallback.
	wake := watchDir(ctx, agentWakeDir(stateDir, agentWakeRelay))
	// A push wake or the app on screen keeps the relay connected for the idle time.
	pushWake := watchDir(ctx, agentWakeDir(stateDir, agentWakePush))
	uiWake := watchDir(ctx, agentWakeDir(stateDir, agentWakeUI))
	awaken := func() {
		if cfg, err := s.RelaySettings(ctx); err == nil {
			stayAwake(cfg)
		}
		if dozing {
			check()
		}
	}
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
		case _, ok := <-pushWake:
			if !ok {
				pushWake = nil
				continue
			}
			fmt.Fprintln(os.Stderr, `{"relay_woken":"push"}`)
			awaken()
		case _, ok := <-uiWake:
			if !ok {
				uiWake = nil
				continue
			}
			awaken()
		case <-dozeTimer.C:
			check()
		case <-busyTimer.C:
			reportBusy()
		case <-activity.kick:
			if cfg, err := s.RelaySettings(ctx); err == nil {
				if busy := activity.busyUntil(dozeIdle(cfg)); busy.After(awakeUntil) {
					awakeUntil = busy
					if wantDoze && !dozing {
						dozeTimer.Stop()
						dozeTimer.Reset(time.Until(awakeUntil) + 100*time.Millisecond)
					}
				}
			}
			reportBusy()
			if dozing {
				check()
			}
		case <-t.C:
			check()
		}
	}
}
