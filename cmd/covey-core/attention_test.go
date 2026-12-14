package main

import (
	"covey/internal/alerts"
	"testing"
	"time"
)

func TestAttentionListAddsReplacesAndClears(t *testing.T) {
	state := t.TempDir()
	now := time.Now().UnixMilli()
	_ = attentionAdd(state, "|c1", attentionEntry{Title: "Claude needs you", Page: "chat:|c1", At: now - 1000})
	_ = attentionAdd(state, "p1|c2", attentionEntry{Title: "Codex asks", Page: "chat:p1|c2", At: now})
	_ = attentionAdd(state, "|c1", attentionEntry{Title: "Claude again", Page: "chat:|c1", At: now + 1000})
	l := attentionList(state)
	if len(l) != 2 || l[0].Key != "|c1" || l[0].Title != "Claude again" || l[1].Key != "p1|c2" {
		t.Fatalf("list: %+v", l)
	}
	_ = attentionRemove(state, "|c1")
	if l := attentionList(state); len(l) != 1 || l[0].Key != "p1|c2" {
		t.Fatalf("after clear: %+v", l)
	}
	// Entries whose chat never said it was answered age out.
	_ = attentionAdd(state, "old", attentionEntry{At: time.Now().Add(-7 * time.Hour).UnixMilli()})
	if l := attentionList(state); len(l) != 1 {
		t.Fatalf("old entry kept: %+v", l)
	}
}

func TestDesktopAlertClearsAttentionWithoutDBus(t *testing.T) {
	state := t.TempDir()
	// Question adds an attention entry; KindClear removes it even with no session bus.
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: question", Kind: alerts.KindQuestion})
	if l := attentionList(state); len(l) != 1 || l[0].Key != "|c9" {
		t.Fatalf("after question: %+v", l)
	}
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: question", Kind: alerts.KindClear})
	if l := attentionList(state); len(l) != 0 {
		t.Fatalf("after clear: %+v", l)
	}
	// A finished alert supersedes an older waiting alert for the same chat.
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: approval", Kind: alerts.KindApproval})
	if l := attentionList(state); len(l) != 1 {
		t.Fatalf("after approval: %+v", l)
	}
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: done", Kind: alerts.KindDone})
	if l := attentionList(state); len(l) != 0 {
		t.Fatalf("after done: %+v", l)
	}
}
