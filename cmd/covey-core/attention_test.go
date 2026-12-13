package main

import (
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
