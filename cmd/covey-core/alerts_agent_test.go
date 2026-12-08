// Tests the alert outbox retries and the Claude/Codex hook installers.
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
	if calls["aa"] != 1 || calls["bb"] != 1 || calls["cc"] != 0 {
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

func TestAddClaudeHooksKeepsSettingsAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	orig := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"other-tool"}]}]}}`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := addClaudeHooks(path, "'/home/u/.local/bin/covey' notify --hook claude")
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	var got map[string]any
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	hooks := got["hooks"].(map[string]any)
	if got["model"] != "opus" || len(hooks["Stop"].([]any)) != 2 || len(hooks["Notification"].([]any)) != 1 {
		t.Fatalf("%s", raw)
	}
	if backup, _ := os.ReadFile(path + ".covey-backup"); string(backup) != orig {
		t.Fatal("no backup")
	}
	if changed, err := addClaudeHooks(path, "covey notify --hook claude"); err != nil || changed {
		t.Fatal("second install changed the file", err)
	}
}

func TestAddCodexNotify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("model = \"gpt\"\n\n[profiles.x]\nnotify = \"ignored\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := addCodexNotify(path, []string{"/bin/covey", "notify", "--codex"})
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), `notify = ["/bin/covey", "notify", "--codex"]`+"\nmodel") {
		t.Fatalf("%s", raw)
	}
	if changed, err := addCodexNotify(path, []string{"/bin/covey", "notify", "--codex"}); err != nil || changed {
		t.Fatal("repeat", changed, err)
	}
	other := filepath.Join(t.TempDir(), "config.toml")
	_ = os.WriteFile(other, []byte("notify = [\"mine\"]\n"), 0o600)
	if _, err := addCodexNotify(other, []string{"covey", "notify", "--codex"}); err == nil {
		t.Fatal("replaced someone else's notify")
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
