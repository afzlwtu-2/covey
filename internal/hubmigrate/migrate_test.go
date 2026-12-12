// Tests the hub migration: copy and verify, path rewrite, link repair, no-overwrite, Undo and the 7-day cleanup.
package hubmigrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const rulesText = "# Rules\nRead ~/AGENTSMD/MEMORIES.md and ~/AGENTSMD/flutter.md.\nSessions live in `~/@TempAgentSessions/<slug>/`.\nNever create .git in `~/AGENTSMD`.\n"

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func link(t *testing.T, target, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

// fakeHome is a laptop before the hub: rules, guides, memories, a session, and agents that
// read the rules in every way Covey meets.
func fakeHome(t *testing.T) string {
	home := t.TempDir()
	write(t, filepath.Join(home, "AGENTS.md"), rulesText)
	write(t, filepath.Join(home, "AGENTSMD", "MEMORIES.md"), "- owner memory\n")
	write(t, filepath.Join(home, "AGENTSMD", "flutter.md"), "Flutter guide; see ~/AGENTSMD/network-data.md\n")
	write(t, filepath.Join(home, "@TempAgentSessions", "s1", "PROGRESS.md"), "Next: finish ~/AGENTSMD/x\n")
	write(t, filepath.Join(home, "@TempAgentSessions", "s1", "logs", "run.log"), "log\n")
	link(t, "PROGRESS.md", filepath.Join(home, "@TempAgentSessions", "s1", "latest"))
	link(t, "../AGENTS.md", filepath.Join(home, ".codex", "AGENTS.md"))
	link(t, "../AGENTS.md", filepath.Join(home, ".qwen", "QWEN.md"))
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	link(t, "../AGENTS.md", filepath.Join(home, ".gemini", "AGENTS.md"))
	write(t, filepath.Join(home, ".codex-work", "config.toml"), "")
	write(t, filepath.Join(home, ".codex-work", "AGENTS.md"), rulesText) // a copy of the rules
	write(t, filepath.Join(home, ".claude", "CLAUDE.md"),
		"Your rules are in `~/AGENTS.md`. Claude Code loads it on its own for any directory under `~`. If it is not already in your context, read it before acting.\n")
	return home
}

func states(links []Link) map[string]string {
	out := map[string]string{}
	for _, l := range links {
		out[l.Path] = l.State
	}
	return out
}

func TestMigrateMovesRewritesAndLinks(t *testing.T) {
	home := fakeHome(t)
	o := Options{Home: home}
	scan, err := ScanHome(o)
	if err != nil {
		t.Fatal(err)
	}
	if scan.Migrated || scan.Files != 6 || len(scan.Conflicts) > 0 {
		t.Fatalf("scan: %+v", scan)
	}
	if st := states(scan.Links); st[filepath.Join(home, ".codex", "AGENTS.md")] != "old" ||
		st[filepath.Join(home, ".gemini", "GEMINI.md")] != "missing" ||
		st[filepath.Join(home, ".claude", "CLAUDE.md")] != "old" {
		t.Fatalf("links before: %v", st)
	}
	after, id, err := Apply(o)
	if err != nil {
		t.Fatal(err)
	}
	hub := filepath.Join(home, ".afzl-covey")
	if !after.Migrated || id == "" {
		t.Fatalf("after: %+v %q", after, id)
	}
	rules := read(t, filepath.Join(hub, "AGENTS.md"))
	for _, want := range []string{"~/.afzl-covey/memories/MEMORIES.md", "~/.afzl-covey/guides/flutter.md", "`~/.afzl-covey/sessions/<slug>/`", "in `~/.afzl-covey`."} {
		if !strings.Contains(rules, want) {
			t.Fatalf("rules not rewritten (%s): %s", want, rules)
		}
	}
	if strings.Contains(rules, "AGENTSMD") || strings.Contains(read(t, filepath.Join(hub, "guides", "flutter.md")), "~/AGENTSMD") {
		t.Fatal("old paths left in the hub's rules or guides")
	}
	// Session notes are history: copied as they were.
	if read(t, filepath.Join(hub, "sessions", "s1", "PROGRESS.md")) != "Next: finish ~/AGENTSMD/x\n" {
		t.Fatal("session notes changed")
	}
	if target, err := os.Readlink(filepath.Join(hub, "sessions", "s1", "latest")); err != nil || target != "PROGRESS.md" {
		t.Fatalf("session link not kept: %q %v", target, err)
	}
	if read(t, filepath.Join(hub, "memories", "MEMORIES.md")) != "- owner memory\n" {
		t.Fatal("memories not moved")
	}
	// ~/AGENTS.md is gone (owner decision); the other old paths still read through links.
	if _, err := os.Lstat(filepath.Join(home, "AGENTS.md")); err == nil {
		t.Fatal("~/AGENTS.md kept")
	}
	if read(t, filepath.Join(home, "AGENTSMD", "MEMORIES.md")) != "- owner memory\n" ||
		read(t, filepath.Join(home, "@TempAgentSessions", "s1", "logs", "run.log")) != "log\n" {
		t.Fatal("old paths do not read through")
	}
	for p, st := range states(after.Links) {
		if st != "ok" {
			t.Fatalf("%s is %s after the migration: %+v", p, st, after.Links)
		}
	}
	claude := read(t, filepath.Join(home, ".claude", "CLAUDE.md"))
	if !strings.HasPrefix(claude, "@~/.afzl-covey/AGENTS.md\n") || strings.Contains(claude, "~/AGENTS.md") || strings.Contains(claude, "on its own") {
		t.Fatalf("CLAUDE.md: %q", claude)
	}
	// Every agent reads the same rules through its link.
	for _, p := range []string{".codex/AGENTS.md", ".qwen/QWEN.md", ".gemini/GEMINI.md", ".gemini/AGENTS.md", ".codex-work/AGENTS.md"} {
		if read(t, filepath.Join(home, p)) != rules {
			t.Fatalf("%s does not read the hub's rules", p)
		}
	}
	if len(after.Rollbacks) != 1 || after.Rollbacks[0].ID != id {
		t.Fatalf("rollbacks: %+v", after.Rollbacks)
	}
	// A second run only checks: nothing left to move.
	if _, id2, err := Apply(o); err != nil || id2 != "" {
		t.Fatalf("second run: %q %v", id2, err)
	}
}

func TestMigrateUndoPutsEverythingBack(t *testing.T) {
	home := fakeHome(t)
	o := Options{Home: home}
	_, id, err := Apply(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := Undo(o, id); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(home, "AGENTS.md")) != rulesText {
		t.Fatal("rules not back")
	}
	if st, err := os.Lstat(filepath.Join(home, "AGENTSMD", "flutter.md")); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("guide not back as a file: %v", err)
	}
	if st, err := os.Lstat(filepath.Join(home, "@TempAgentSessions")); err != nil || !st.IsDir() {
		t.Fatalf("sessions not back as a folder: %v", err)
	}
	if target, _ := os.Readlink(filepath.Join(home, ".codex", "AGENTS.md")); target != "../AGENTS.md" {
		t.Fatalf("codex link not restored: %q", target)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gemini", "GEMINI.md")); err == nil {
		t.Fatal("a link Covey made is still there")
	}
	if !strings.Contains(read(t, filepath.Join(home, ".claude", "CLAUDE.md")), "on its own") {
		t.Fatal("CLAUDE.md not restored")
	}
	if read(t, filepath.Join(home, ".codex-work", "AGENTS.md")) != rulesText {
		t.Fatal("the copied rules file not restored")
	}
	// The hub's copies are kept aside, never deleted.
	if read(t, filepath.Join(home, ".afzl-covey", ".rollback", id, "hub-copies", "memories", "MEMORIES.md")) != "- owner memory\n" {
		t.Fatal("hub copies not kept")
	}
	if Undo(o, id) == nil {
		t.Fatal("undone twice")
	}
	if Undo(o, "../x") == nil {
		t.Fatal("rollback id escaped the hub")
	}
}

func TestMigrateNeverOverwritesTheHub(t *testing.T) {
	home := fakeHome(t)
	write(t, filepath.Join(home, ".afzl-covey", "guides", "flutter.md"), "the owner's own edit\n")
	o := Options{Home: home}
	if _, _, err := Apply(o); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Fatalf("err = %v", err)
	}
	if read(t, filepath.Join(home, ".afzl-covey", "guides", "flutter.md")) != "the owner's own edit\n" ||
		read(t, filepath.Join(home, "AGENTS.md")) != rulesText {
		t.Fatal("a conflict changed files")
	}
	if target, _ := os.Readlink(filepath.Join(home, ".codex", "AGENTS.md")); target != "../AGENTS.md" {
		t.Fatal("a conflict changed links")
	}
}

func TestMigrateKeepsAnAgentsOwnRules(t *testing.T) {
	home := fakeHome(t)
	if err := os.Remove(filepath.Join(home, ".qwen", "QWEN.md")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".qwen", "QWEN.md"), "Qwen only\n")
	after, _, err := Apply(Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if states(after.Links)[filepath.Join(home, ".qwen", "QWEN.md")] != "custom" || read(t, filepath.Join(home, ".qwen", "QWEN.md")) != "Qwen only\n" {
		t.Fatal("an agent's own rules file was replaced")
	}
}

func TestCleanupEndsTheRollbackAfterSevenDays(t *testing.T) {
	home := fakeHome(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	o := Options{Home: home, Now: func() time.Time { return now }}
	_, id, err := Apply(o)
	if err != nil {
		t.Fatal(err)
	}
	if ended, _ := Cleanup(o); len(ended) != 0 {
		t.Fatal("ended early")
	}
	now = now.Add(8 * 24 * time.Hour)
	ended, err := Cleanup(o)
	if err != nil || len(ended) != 1 || ended[0] != id {
		t.Fatalf("ended %v %v", ended, err)
	}
	for _, p := range []string{"AGENTSMD", "@TempAgentSessions"} {
		if _, err := os.Lstat(filepath.Join(home, p)); err == nil {
			t.Fatalf("%s still there after the rollback ended", p)
		}
	}
	if read(t, filepath.Join(home, ".afzl-covey", "guides", "flutter.md")) == "" {
		t.Fatal("cleanup touched the hub")
	}
}

// A copy that fails before any original moves takes back what it copied and offers no Undo
// (Android refused the hard link the first version placed copies with).
func TestFailedCopyLeavesNoRollback(t *testing.T) {
	home := fakeHome(t)
	sessions := filepath.Join(home, ".afzl-covey", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sessions, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(sessions, 0o700)
	o := Options{Home: home}
	if _, id, err := Apply(o); err == nil || id != "" {
		t.Fatalf("apply into a read-only folder: id %q err %v", id, err)
	}
	if st := Status(o); len(st.Rollbacks) != 0 || st.Migrated {
		t.Fatalf("status after a failed move: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(home, ".afzl-covey", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("copied rules left behind: %v", err)
	}
	if read(t, filepath.Join(home, "AGENTS.md")) != rulesText {
		t.Fatal("the original changed")
	}
	// An older version's leftover record of a run that moved nothing is not offered either.
	stale := filepath.Join(home, ".afzl-covey", ".rollback", "20261212T000000Z-old")
	write(t, filepath.Join(stale, "manifest.json"), `{"id":"20261212T000000Z-old","created":1,"expires":9999999999999}`)
	if st := Status(o); len(st.Rollbacks) != 0 {
		t.Fatalf("stale record listed: %+v", st.Rollbacks)
	}
	// Once the folder is writable the move succeeds.
	_ = os.Chmod(sessions, 0o700)
	if _, id, err := Apply(o); err != nil || id == "" {
		t.Fatalf("retry: %q %v", id, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("the stale record stayed")
	}
}
