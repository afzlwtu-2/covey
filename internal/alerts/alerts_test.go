// Tests alert sanitising, hook parsing, and the receive history and dedupe.
package alerts

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestSanitizeBoundsFields(t *testing.T) {
	a := Alert{ID: "not-hex", Title: strings.Repeat("x", 300), Body: "line\x1b[2J\nnext", Kind: "PANIC"}.Sanitize()
	if len(a.ID) != 32 || a.Kind != KindInfo || len(a.Title) > 124 {
		t.Fatalf("unexpected %+v", a)
	}
	if strings.ContainsRune(a.Body, 0x1b) || !strings.Contains(a.Body, "\n") {
		t.Fatalf("body not cleaned: %q", a.Body)
	}
	if (Alert{}).Sanitize().Title == "" {
		t.Fatal("empty title")
	}
}

func TestReceiveHistoryDedupeAndOff(t *testing.T) {
	state := t.TempDir()
	a := Alert{ID: NewID(), Title: "Claude finished", FromID: "peer", At: 1}.Sanitize()
	if fresh, err := Receive(state, a); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	if fresh, err := Receive(state, a); err != nil || fresh {
		t.Fatal("repeat stored", fresh, err)
	}
	if got := History(state); len(got) != 1 || got[0].ID != a.ID {
		t.Fatalf("%+v", got)
	}
	if entries, _ := os.ReadDir(InboxDir(state)); len(entries) != 1 {
		t.Fatalf("inbox has %d", len(entries))
	}
	if st, _ := os.Stat(Dir(state)); st.Mode().Perm() != 0o700 {
		t.Fatalf("alerts dir mode %v", st.Mode().Perm())
	}
	off := false
	if err := SaveSettings(state, Settings{Receive: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := Receive(state, Alert{ID: NewID(), Title: "x"}); !errors.Is(err, ErrOff) {
		t.Fatal(err)
	}
	if err := Dismiss(state, a.ID); err != nil || len(History(state)) != 0 {
		t.Fatal(err)
	}
}

func TestQueueWritesPrivateOutbox(t *testing.T) {
	state := t.TempDir()
	q, err := Queue(state, Alert{Title: "t", From: "spoof", FromID: "spoof"})
	if err != nil || q.From != "" || q.FromID != "" || q.At == 0 {
		t.Fatalf("%+v %v", q, err)
	}
	entries, _ := os.ReadDir(OutboxDir(state))
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), q.ID+".json") {
		t.Fatalf("%v", entries)
	}
	info, _ := entries[0].Info()
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
}

func TestClaudePrompt(t *testing.T) {
	if p, ok := ClaudePrompt([]byte(`{"hook_event_name":"UserPromptSubmit","prompt":"<task-notification>x"}`)); !ok || p != "<task-notification>x" {
		t.Fatalf("UserPromptSubmit = %q, %v", p, ok)
	}
	if _, ok := ClaudePrompt([]byte(`{"hook_event_name":"PostToolUse"}`)); ok {
		t.Fatal("PostToolUse reported as a prompt")
	}
}

func TestClearReachesTheInboxOnly(t *testing.T) {
	state := t.TempDir()
	a := Alert{ID: NewID(), Title: "Claude: fix", Kind: KindClear, Chat: "c1", FromID: "laptop", At: 2}.Sanitize()
	if a.Kind != KindClear || a.Chat != "c1" {
		t.Fatalf("sanitized: %+v", a)
	}
	if _, err := Receive(state, a); err != nil {
		t.Fatal(err)
	}
	if h := History(state); len(h) != 0 {
		t.Fatalf("a clear went into the history: %+v", h)
	}
	if entries, _ := os.ReadDir(InboxDir(state)); len(entries) != 1 {
		t.Fatalf("inbox has %d", len(entries))
	}
}
