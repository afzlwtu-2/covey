// Checks that chat items whose journal write failed are written by the next save instead of being lost.
package agentchat

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestJournalWriteFailureIsRetried(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "jr1", Title: "journal"})
	s.upsert(Item{ID: "a", Kind: KindUser, Text: "first"})
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(s.dir, "items.jsonl")
	// The append fails (the journal cannot be opened for writing).
	if err := os.Chmod(journal, 0o400); err != nil {
		t.Fatal(err)
	}
	s.upsert(Item{ID: "b", Kind: KindText, Text: "second"})
	if err := s.save(); err == nil {
		t.Fatal("a failed append was reported as saved")
	}
	if err := os.Chmod(journal, 0o600); err != nil {
		t.Fatal(err)
	}
	// Nothing changed since, yet the next save writes what the failed one missed.
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	back, err := loadSession(m, s.dir)
	if err != nil {
		t.Fatal(err)
	}
	items := back.Events(context.Background(), 0, 0).Items
	if len(items) != 2 || items[1].Text != "second" {
		t.Fatalf("journal after a failed write: %+v", items)
	}
}

func TestDeletedChatCannotBeSavedAgain(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "removed", Title: "journal"})
	m.mu.Lock()
	m.sessions[s.info.ID] = s
	m.mu.Unlock()
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(s.Info().ID); err != nil {
		t.Fatal(err)
	}
	// A flusher may still hold the old session after it checked whether it was live.
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatalf("deleted chat journal was recreated: %v", err)
	}
}
