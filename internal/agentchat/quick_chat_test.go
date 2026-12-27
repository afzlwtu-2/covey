// Tests Quick Chat isolated /tmp/chat-id-xxxxxxx creation & cleanup, home directory exclusion, and pinned/managed folders.
package agentchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuickChatAndHomeExclusion(t *testing.T) {
	m, _ := newTestManager(t)
	home := envValue(m.Launcher.environ(), "HOME")
	proj := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	// Starting a chat with Cwd == home must redirect into an isolated /tmp/chat-id-xxxxxxx dir.
	q1, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: home})
	if err != nil {
		t.Fatalf("Create(home): %v", err)
	}
	if !q1.Quick {
		t.Fatalf("expected Quick=true when starting with home dir, got %+v", q1)
	}
	if q1.Cwd == home || !strings.HasPrefix(filepath.Base(q1.Cwd), quickChatPrefix) {
		t.Fatalf("expected isolated chat-id dir, got %q", q1.Cwd)
	}
	st, err := os.Stat(q1.Cwd)
	if err != nil || !st.IsDir() {
		t.Fatalf("quick chat dir not created: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o750 {
		t.Fatalf("expected 0750 permissions on quick chat dir, got %o", perm)
	}

	// Starting an explicit Quick chat also creates an isolated dir.
	q2, err := m.Create(CreateRequest{Provider: "fake-acp", Quick: true})
	if err != nil {
		t.Fatalf("Create(quick): %v", err)
	}
	if !q2.Quick || q2.Cwd == q1.Cwd {
		t.Fatalf("expected distinct quick dir, got %+v", q2)
	}

	// Regular project folder works as expected and appears in recentDirs; home & quick dirs never do.
	p1, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: proj})
	if err != nil {
		t.Fatalf("Create(proj): %v", err)
	}
	if p1.Quick || p1.Cwd != proj {
		t.Fatalf("expected regular project chat in %s, got %+v", proj, p1)
	}
	recent := m.recentDirs(home)
	if len(recent) != 1 || recent[0] != proj {
		t.Fatalf("recentDirs = %v, want [%s]", recent, proj)
	}

	// Pinning folders persists, rejects home & quick dirs.
	if _, err := m.TogglePinFolder(home, true); err == nil {
		t.Fatal("expected error pinning home directory")
	}
	if _, err := m.TogglePinFolder(q1.Cwd, true); err == nil {
		t.Fatal("expected error pinning quick chat directory")
	}
	pinned, err := m.TogglePinFolder(proj, true)
	if err != nil || len(pinned) != 1 || pinned[0] != proj {
		t.Fatalf("TogglePinFolder(pin): %v err=%v", pinned, err)
	}
	if got := m.PinnedFolders(); len(got) != 1 || got[0] != proj {
		t.Fatalf("PinnedFolders = %v, want [%s]", got, proj)
	}

	// DeleteFolderChats(quickOnly: true) deletes both quick chats and cleans up their /tmp dirs.
	q1Dir, q2Dir := q1.Cwd, q2.Cwd
	n, err := m.DeleteFolderChats("", true)
	if err != nil || n != 2 {
		t.Fatalf("DeleteFolderChats(quick): n=%d err=%v", n, err)
	}
	if _, err := os.Stat(q1Dir); !os.IsNotExist(err) {
		t.Fatalf("expected quick chat dir %s removed, err=%v", q1Dir, err)
	}
	if _, err := os.Stat(q2Dir); !os.IsNotExist(err) {
		t.Fatalf("expected quick chat dir %s removed, err=%v", q2Dir, err)
	}

	// DeleteFolderChats(proj) deletes the project chat and unpins proj, without touching proj on disk.
	n, err = m.DeleteFolderChats(proj, false)
	if err != nil || n != 1 {
		t.Fatalf("DeleteFolderChats(proj): n=%d err=%v", n, err)
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatalf("real project folder must never be deleted: %v", err)
	}
	if got := m.PinnedFolders(); len(got) != 0 {
		t.Fatalf("expected deleted folder unpinned, got %v", got)
	}
}

func TestStartupPurgesLegacyHomeSessions(t *testing.T) {
	state := t.TempDir()
	home := filepath.Join(t.TempDir(), "home-user")
	proj := filepath.Join(t.TempDir(), "proj-a")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home}
	launcher := &Launcher{Env: func() []string { return env }, Shell: "/bin/sh"}
	m1 := NewManager(state, launcher)
	// Persist one legacy $HOME session and one real project session on disk.
	homeSess := newSession(m1, Info{ID: "legacy-home", Provider: "claude", Cwd: home, Status: StatusSleeping})
	projSess := newSession(m1, Info{ID: "keep-proj", Provider: "claude", Cwd: proj, Status: StatusSleeping})
	if err := homeSess.save(); err != nil {
		t.Fatal(err)
	}
	if err := projSess.save(); err != nil {
		t.Fatal(err)
	}

	m2 := NewManager(state, launcher)
	if _, err := m2.Get("legacy-home"); err == nil {
		t.Fatal("expected legacy $HOME session to be purged on startup")
	}
	if _, err := os.Stat(homeSess.dir); !os.IsNotExist(err) {
		t.Fatalf("expected legacy $HOME session dir removed, err=%v", err)
	}
	if _, err := m2.Get("keep-proj"); err != nil {
		t.Fatalf("expected project session preserved, err=%v", err)
	}
}

func TestQuickChatRecreatesWipedTempDirOnWakeAndHandoff(t *testing.T) {
	m, _ := newTestManager(t)
	waitIdle := func(id string) {
		t.Helper()
		waitFor(t, m, id, "idle", func(i Info, _ []Item) bool { return i.Live && i.Status == StatusIdle })
	}
	q, err := m.Create(CreateRequest{Provider: "fake-acp", Quick: true})
	if err != nil {
		t.Fatalf("Create(quick): %v", err)
	}
	waitIdle(q.ID)
	if err := m.Stop(q.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Simulate a reboot or /tmp cleanup removing the Quick Chat folder while the chat sleeps.
	if err := os.RemoveAll(q.Cwd); err != nil {
		t.Fatalf("RemoveAll(%s): %v", q.Cwd, err)
	}
	if _, err := os.Stat(q.Cwd); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed, err=%v", q.Cwd, err)
	}

	// Sending a prompt wakes the chat and recreates its isolated /tmp/chat-id-* folder with 0750.
	if err := m.Prompt(q.ID, "hello after reboot"); err != nil {
		t.Fatalf("Prompt after /tmp wipe: %v", err)
	}
	waitFor(t, m, q.ID, "reply after reboot", func(i Info, items []Item) bool {
		if !i.Live || i.Status != StatusIdle {
			return false
		}
		for _, it := range items {
			if it.Kind == KindText && strings.TrimSpace(it.Text) != "" {
				return true
			}
		}
		return false
	})
	st, err := os.Stat(q.Cwd)
	if err != nil || !st.IsDir() {
		t.Fatalf("quick chat dir not recreated on wake: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o750 {
		t.Fatalf("expected 0750 permissions on recreated quick chat dir, got %o", perm)
	}

	// A handoff or resume pointing at a wiped Quick Chat folder also recreates it instead of failing.
	if err := m.Stop(q.ID); err != nil {
		t.Fatalf("Stop before handoff: %v", err)
	}
	if err := os.RemoveAll(q.Cwd); err != nil {
		t.Fatalf("RemoveAll(%s): %v", q.Cwd, err)
	}
	sibling, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: q.Cwd, from: q.ID})
	if err != nil {
		t.Fatalf("Create(handoff into wiped quick dir): %v", err)
	}
	if !sibling.Quick || sibling.Cwd != q.Cwd {
		t.Fatalf("expected sibling quick chat in %s, got %+v", q.Cwd, sibling)
	}
	waitIdle(sibling.ID)

	// Deleting the first chat keeps the shared Quick Chat folder while its handoff sibling still uses it.
	if err := m.Delete(q.ID); err != nil {
		t.Fatalf("Delete(first): %v", err)
	}
	if st, err := os.Stat(q.Cwd); err != nil || !st.IsDir() {
		t.Fatalf("shared quick dir removed while sibling still exists: %v", err)
	}
	if err := m.Delete(sibling.ID); err != nil {
		t.Fatalf("Delete(sibling): %v", err)
	}
	if _, err := os.Stat(q.Cwd); !os.IsNotExist(err) {
		t.Fatalf("expected quick dir removed after last sibling deleted, err=%v", err)
	}
}

func TestMissingProjectDirReportsClearError(t *testing.T) {
	m, _ := newTestManager(t)
	proj := filepath.Join(t.TempDir(), "vanished-project")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: proj})
	if err != nil {
		t.Fatalf("Create(proj): %v", err)
	}
	waitFor(t, m, p.ID, "idle", func(i Info, _ []Item) bool { return i.Live && i.Status == StatusIdle })
	if err := m.Stop(p.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := os.RemoveAll(proj); err != nil {
		t.Fatal(err)
	}

	s, err := m.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = m.ensureLive(s)
	if err == nil {
		t.Fatal("expected error waking chat in deleted project folder")
	}
	if !strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "fork/exec") {
		t.Fatalf("expected clear missing-folder error without fork/exec, got: %v", err)
	}
	if _, statErr := os.Stat(proj); !os.IsNotExist(statErr) {
		t.Fatalf("deleted project folder must not be silently recreated, err=%v", statErr)
	}
}
