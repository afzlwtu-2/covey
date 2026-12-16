// Tests device reachability helpers for the Covey MCP: fresh/stale address ordering, unreachable-error detection, the keep-awake restore script and the auto-wake wrapper's pass-through cases.
package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"covey/internal/storage"
)

func TestPeerAddressesFreshFirst(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	recs := []storage.EndpointObservation{
		{Endpoint: "10.97.233.172:8731", Network: "agents", Observed: now.Add(-13 * time.Hour).Unix()},
		{Endpoint: "10.100.102.36:8731", Network: "wlan0:10.100.102.37:10.100.102.0/24", Observed: now.Add(-5 * time.Minute).Unix()},
		{Endpoint: "10.100.102.36:8731", Network: "agents", Observed: now.Add(-6 * time.Minute).Unix()},
	}
	got := peerAddresses(recs, now)
	if len(got) != 2 || got[0].Address != "10.100.102.36:8731" || got[0].State != "fresh" || got[1].State != "stale" || got[1].Age != "13h ago" {
		t.Fatalf("addresses: %+v", got)
	}
	// Nothing recent: every address is stale.
	got = peerAddresses(recs, now.Add(48*time.Hour))
	if got[0].State != "stale" {
		t.Fatalf("old address marked fresh: %+v", got[0])
	}
}

func TestUnreachable(t *testing.T) {
	for _, s := range []string{"cannot reach POCO: dial tcp: i/o timeout", "connect: connection refused", "peer is offline on relay"} {
		if !unreachable(errors.New(s)) {
			t.Errorf("%q should count as unreachable", s)
		}
	}
	for _, err := range []error{nil, errors.New("403 ssh_approval_required"), errors.New("tab is required")} {
		if unreachable(err) {
			t.Errorf("%v is not a reachability error", err)
		}
	}
}

func TestRestoreScriptUndoesOnlyTheLease(t *testing.T) {
	s := restoreScript(awakeLease{ScreenOff: "60000", StayOn: "0", DozeOn: true, Whitelisted: []string{"com.example.app"}})
	for _, want := range []string{"screen_off_timeout '60000'", "stay_on_while_plugged_in '0'", "cmd deviceidle enable", "whitelist -'com.example.app'"} {
		if !strings.Contains(s, want) {
			t.Errorf("restore lacks %q: %s", want, s)
		}
	}
	if strings.Contains(s, "com.termux") {
		t.Fatal("restore must not touch entries it did not add")
	}
	// Doze that was off before the lease stays off.
	if s := restoreScript(awakeLease{ScreenOff: "60000", StayOn: "3"}); strings.Contains(s, "deviceidle enable") {
		t.Fatalf("doze enabled although it was off: %s", s)
	}
}

func TestWithWakePassesThrough(t *testing.T) {
	e := &mcpEnv{state: shortState(t)}
	calls := 0
	run := withWake(func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
		calls++
		return nil, errors.New("tab is required")
	})
	if _, err := run(context.Background(), e, map[string]any{}); err == nil || calls != 1 {
		t.Fatalf("non-reachability errors are returned at once: %v, %d calls", err, calls)
	}
	calls = 0
	run = withWake(func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
		calls++
		return nil, errors.New("connection refused")
	})
	// This device (no device argument outside a chat) is never woken.
	if _, err := run(context.Background(), e, map[string]any{}); err == nil || calls != 1 {
		t.Fatalf("this device: %v, %d calls", err, calls)
	}
}
