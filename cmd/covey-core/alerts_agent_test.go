// Tests the alert outbox: subscribers only, retries and expiry.
package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/storage"
)

func TestAlertOutboxRetriesUnreachableDevices(t *testing.T) {
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range [][2]string{{"aa", "phone"}, {"bb", "tablet"}} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, p[0], p[1], "paired"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, "cc", "gone", "revoked"); err != nil {
		t.Fatal(err)
	}
	// Only subscribed devices that may still open a terminal here get alerts: dd never
	// subscribed, ee paused, ff lost its terminal grant and cc is no longer paired.
	for _, p := range [][2]string{{"dd", "laptop"}, {"ee", "watch"}, {"ff", "old"}} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, p[0], p[1], "paired"); err != nil {
			t.Fatal(err)
		}
	}
	for id, st := range map[string]string{"aa": agentwatch.On, "bb": agentwatch.On, "cc": agentwatch.On, "ee": agentwatch.Paused, "ff": agentwatch.On} {
		if _, err := agentwatch.SetSubscriber(state, id, "", st); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"aa", "bb", "dd", "ee"} {
		if _, err := s.SetAgentSSHAccess(context.Background(), id, true); err != nil {
			t.Fatal(err)
		}
	}
	queued, err := alerts.Queue(state, alerts.Alert{Title: "Claude finished", Kind: "done"})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	calls := map[string]int{}
	var mu sync.Mutex
	tabletUp := false
	o := &alertOutbox{state: state, store: s, items: map[string]*outboxItem{}, now: func() time.Time { return clock },
		post: func(_ context.Context, peer string, body []byte) (alertResult, string) {
			mu.Lock()
			calls[peer]++
			mu.Unlock()
			var a alerts.Alert
			if json.Unmarshal(body, &a) != nil || a.ID != queued.ID {
				t.Errorf("body %s", body)
			}
			if peer == "bb" && !tabletUp {
				return alertUnreachable, "unreachable"
			}
			return alertDelivered, "delivered"
		}}
	o.scan()
	next := o.due(context.Background())
	if calls["aa"] != 1 || calls["bb"] != 1 || len(calls) != 2 {
		t.Fatalf("calls %v", calls)
	}
	if next.Sub(clock) != alertFirstRetry {
		t.Fatalf("next retry in %v", next.Sub(clock))
	}
	// Not due yet: nothing is sent.
	o.scan()
	o.due(context.Background())
	if calls["bb"] != 1 || calls["aa"] != 1 {
		t.Fatalf("early retry %v", calls)
	}
	clock = clock.Add(alertFirstRetry)
	tabletUp = true
	o.scan()
	if next := o.due(context.Background()); !next.IsZero() {
		t.Fatalf("still pending until %v", next)
	}
	if calls["aa"] != 1 || calls["bb"] != 2 {
		t.Fatalf("calls %v", calls)
	}
	if entries, _ := os.ReadDir(alerts.OutboxDir(state)); len(entries) != 0 {
		t.Fatalf("outbox not emptied: %v", entries)
	}
	raw, _ := os.ReadFile(alerts.SentPath(state))
	if !strings.Contains(string(raw), `"tablet":"delivered"`) {
		t.Fatalf("last sent %s", raw)
	}
}

func TestAlertOutboxDropsExpired(t *testing.T) {
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, "aa", "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	if _, err := alerts.Queue(state, alerts.Alert{Title: "old"}); err != nil {
		t.Fatal(err)
	}
	sent := 0
	o := &alertOutbox{state: state, store: s, items: map[string]*outboxItem{},
		now:  func() time.Time { return time.Now().Add(alertExpiry + time.Minute) },
		post: func(context.Context, string, []byte) (alertResult, string) { sent++; return alertUnreachable, "" }}
	o.scan()
	if next := o.due(context.Background()); !next.IsZero() || sent != 0 {
		t.Fatalf("expired alert sent=%d next=%v", sent, next)
	}
}

func TestNotifyBellIsAcceptedAndIgnored(t *testing.T) {
	state := t.TempDir()
	if err := notifyCommand(state, []string{"notify", "--bell"}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(alerts.OutboxDir(state)); len(entries) != 0 {
		t.Fatal("a bell was queued")
	}
}

func TestHookCommandUsesOnlyThisStatesWrapper(t *testing.T) {
	home, state, other := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, ".local", "bin"))
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(st string) {
		script := "#!/bin/sh\n# covey-cli-wrapper (managed by Covey)\nexec '/x/covey-core' --state '" + st + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "covey"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(other)
	if got := notifyHookCommand(state); got[0] == filepath.Join(bin, "covey") || got[2] != state {
		t.Fatalf("used another state's wrapper: %v", got)
	}
	write(state)
	if got := notifyHookCommand(state); len(got) != 2 || got[0] != filepath.Join(bin, "covey") {
		t.Fatalf("%v", got)
	}
}

func TestAgentsCommandUsesTheRunningAgentsLink(t *testing.T) {
	state := t.TempDir()
	if iface, _ := agentLANContext(state); iface != "" {
		t.Fatal(iface)
	}
	_ = os.WriteFile(filepath.Join(state, "agent-status.json"), []byte(`{"running":false,"interface":"eth0","cidr":"10.0.0.0/24","endpoint":"10.0.0.2:4000"}`), 0o600)
	if iface, _ := agentLANContext(state); iface != "" {
		t.Fatal("used a stopped agent's link")
	}
	_ = os.WriteFile(filepath.Join(state, "agent-status.json"), []byte(`{"running":true,"interface":"eth0","cidr":"10.0.0.0/24","endpoint":"10.0.0.2:4000"}`), 0o600)
	if iface, cidr := agentLANContext(state); iface != "eth0" || cidr != "10.0.0.2/24" {
		t.Fatal(iface, cidr)
	}
}

// A chat's alert also goes to the device that started it, which need not subscribe, as long
// as that device may still open a terminal here; the extra address is never sent.
func TestAlertOutboxTellsTheDeviceThatStartedTheChat(t *testing.T) {
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range [][2]string{{"aa", "phone"}, {"bb", "tablet"}, {"cc", "old"}} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, p[0], p[1], "paired"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := agentwatch.SetSubscriber(state, "aa", "", agentwatch.On); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"aa", "bb"} {
		if _, err := s.SetAgentSSHAccess(context.Background(), id, true); err != nil {
			t.Fatal(err)
		}
	}
	calls := map[string]int{}
	var mu sync.Mutex
	o := &alertOutbox{state: state, store: s, items: map[string]*outboxItem{}, now: time.Now,
		post: func(_ context.Context, peer string, body []byte) (alertResult, string) {
			mu.Lock()
			calls[peer]++
			mu.Unlock()
			if strings.Contains(string(body), `"also"`) {
				t.Errorf("the extra address was sent: %s", body)
			}
			return alertDelivered, "delivered"
		}}
	if _, err := alerts.Queue(state, alerts.Alert{Title: "Codex: tests", Kind: "done", Source: "chat", Chat: "c1", Also: "bb"}); err != nil {
		t.Fatal(err)
	}
	// cc started a chat but has no terminal grant any more.
	if _, err := alerts.Queue(state, alerts.Alert{Title: "Codex: other", Kind: "done", Source: "chat", Chat: "c2", Also: "cc"}); err != nil {
		t.Fatal(err)
	}
	o.scan()
	o.due(context.Background())
	if calls["aa"] != 2 || calls["bb"] != 1 || calls["cc"] != 0 {
		t.Fatalf("calls %v", calls)
	}
}
