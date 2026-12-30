// Tests device reachability helpers for the Covey MCP: fresh/stale address ordering, unreachable-error detection, the keep-awake restore script and the auto-wake wrapper's pass-through cases.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// A phone that waits for "Allow debugging" is not a failure: adb_connect says so and goes on by
// itself once the owner accepts.
func TestADBConnectWaitsForApproval(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	script := `#!/bin/sh
st=$(cat "` + state + `")
case "$1" in
  connect) echo "$*" >> "` + dir + `/connects"
    case "$st" in
      unauthorized|gone) echo "failed to authenticate to $2" ;;
      refused) echo "failed to connect to $2: Connection refused" ;;
      *) echo "connected to $2" ;;
    esac ;;
  devices) echo "List of devices attached"; case "$st" in gone|refused) ;; *) printf '%s\t%s\n' 10.0.0.9:5555 "$st" ;; esac ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := adbApprovalPoll
	adbApprovalPoll = 20 * time.Millisecond
	t.Cleanup(func() { adbApprovalPoll = old })
	set := func(s string) {
		t.Helper()
		if err := os.WriteFile(state+".new", []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(state+".new", state); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	var approval *adbApproval
	for _, s := range []string{"unauthorized", "gone"} {
		set(s)
		if err := adbConnect(ctx, "10.0.0.9:5555", "POCO"); !errors.As(err, &approval) || !strings.Contains(err.Error(), "POCO is asking") {
			t.Fatalf("%s: %v", s, err)
		}
	}
	set("refused")
	if err := adbConnect(ctx, "10.0.0.9:5555", "POCO"); err == nil || errors.As(err, new(*adbApproval)) || !strings.Contains(err.Error(), "refused") {
		t.Fatal(err)
	}
	set("unauthorized")
	_ = os.Remove(filepath.Join(dir, "connects"))
	if waitADBApproval(ctx, approval, 200*time.Millisecond) {
		t.Fatal("approved without an answer")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "connects")); len(b) != 0 {
		t.Fatalf("connecting again closes the prompt: %s", b)
	}
	time.AfterFunc(100*time.Millisecond, func() { set("device") })
	if !waitADBApproval(ctx, approval, 20*time.Second) {
		t.Fatal("the approval was not seen")
	}
	if err := adbConnect(ctx, "10.0.0.9:5555", "POCO"); err != nil {
		t.Fatal(err)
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
