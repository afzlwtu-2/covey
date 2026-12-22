// Tests for questions an agent asks the owner through Covey (ask_user in `covey mcp`) and for hub edits.
package agentchat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskUnattendedAnswersWithRecommended(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Interaction: ModeUnattended})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.AskOwner(context.Background(), info.ID, AskRequest{Question: "Which colour?", Options: []QOption{{Label: "Blue"}, {Label: "Green (Recommended)"}}, Wait: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "answered" || res.By != "covey" || !strings.HasPrefix(res.Answer, "Green") || res.Mode != ModeUnattended {
		t.Fatalf("result: %+v", res)
	}
}

func TestAskAttendedWaitsForOwner(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.AskOwner(context.Background(), info.ID, AskRequest{Question: "Ship it?", Options: []QOption{{Label: "Yes"}, {Label: "No"}}, Wait: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "pending" || !strings.HasPrefix(res.Request, askPrefix) {
		t.Fatalf("want pending: %+v", res)
	}
	if err := m.Answer(info.ID, Answer{Request: res.Request, Answers: map[string][]string{"q1": {"No"}}}); err != nil {
		t.Fatal(err)
	}
	got, err := m.AskResult(context.Background(), info.ID, res.Request, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "answered" || got.By != "owner" || !strings.Contains(got.Answer, "No") {
		t.Fatalf("answer: %+v", got)
	}
	if _, err := m.AskResult(context.Background(), info.ID, "perm-1", 1); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("a non-ask request must be refused: %v", err)
	}
	if _, err := m.AskOwner(context.Background(), info.ID, AskRequest{Question: " "}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("empty question: %v", err)
	}
}

func TestHubWriteStaysInsideAndKeepsBackup(t *testing.T) {
	m, _ := newTestManager(t)
	home := m.hubPlaces().home
	hub := filepath.Join(home, ".afzl-covey")
	for _, d := range []string{"memories", "guides", "sessions"} {
		if err := os.MkdirAll(filepath.Join(hub, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mem := filepath.Join(hub, "memories", "MEMORIES.md")
	if err := os.WriteFile(mem, []byte("# Memories\n- old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte("# rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: mem, Content: "- new", Append: true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(mem); string(b) != "# Memories\n- old\n- new\n" {
		t.Fatalf("appended: %q", b)
	}
	backups, _ := filepath.Glob(filepath.Join(hub, ".rollback", "hub-edit-*", "*", "**"))
	found := false
	_ = filepath.Walk(filepath.Join(hub, ".rollback"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && filepath.Base(p) == "MEMORIES.md" {
			b, _ := os.ReadFile(p)
			found = string(b) == "# Memories\n- old"
		}
		return nil
	})
	if !found {
		t.Fatalf("no backup of the old text (%v)", backups)
	}
	outside := filepath.Join(home, "notes.md")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	for _, bad := range []HubWriteRequest{
		{Path: outside, Content: "y"},
		{Path: filepath.Join(hub, "memories", "x.sh"), Content: "y", Create: true},
		{Path: filepath.Join(hub, "memories", "..", "..", "notes.md"), Content: "y"},
		{Path: "memories/MEMORIES.md", Content: "y"},
		{Path: filepath.Join(hub, "memories", "new.md"), Content: "y"}, // create not asked
	} {
		if _, err := m.HubWrite(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "x" {
		t.Fatal("a file outside the hub changed")
	}
	link := filepath.Join(hub, "memories", "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: link, Content: "y"}); err == nil {
		t.Fatal("a symlink out of the hub was followed")
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: filepath.Join(hub, "guides", "new.md"), Content: "# New", Create: true}); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Shared AGENTS.md has a hard 8 KiB cap; guides can be larger.
	big := strings.Repeat("rule line\n", 900) // ~9000 bytes
	if _, err := m.HubWrite(HubWriteRequest{Path: filepath.Join(hub, "AGENTS.md"), Content: big}); err == nil {
		t.Fatal("oversized shared AGENTS.md should be rejected")
	}
	if _, err := m.HubWrite(HubWriteRequest{Path: filepath.Join(hub, "guides", "big.md"), Content: big, Create: true}); err != nil {
		t.Fatalf("large guide should be allowed: %v", err)
	}
}

func TestLookPathIn(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "covey")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "plain"), []byte("x"), 0o644)
	if got := lookPathIn("/nonexistent:"+dir, "covey"); got != exe {
		t.Fatalf("found %q", got)
	}
	if got := lookPathIn(dir, "plain"); got != "" {
		t.Fatalf("a non-executable file was taken: %q", got)
	}
}
