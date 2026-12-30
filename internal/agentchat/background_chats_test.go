// Tests for background chats an agent starts from its own chat: hidden from the list, limited, reported to the parent once, kept or removed with it.
package agentchat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func parentChat(t *testing.T, m *Manager) (*Session, string) {
	t.Helper()
	dir := t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: dir, Title: "Portfolio", Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return s.Info().Status == StatusIdle })
	return s, dir
}

func userTexts(s *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, it := range s.items {
		if it.Kind == KindUser {
			b.WriteString(it.Text + "\n")
		}
	}
	return b.String()
}

func TestBackgroundChatReportsToItsParentAndStaysHidden(t *testing.T) {
	old := childGrace
	childGrace = 50 * time.Millisecond
	defer func() { childGrace = old }()
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var seen []Attention
	m.OnAttention = func(a Attention) { mu.Lock(); seen = append(seen, a); mu.Unlock() }
	alertsOf := func(id string) (out []Attention) {
		mu.Lock()
		defer mu.Unlock()
		for _, a := range seen {
			if a.Info.ID == id {
				out = append(out, a)
			}
		}
		return out
	}
	parent, dir := parentChat(t, m)
	pid := parent.Info().ID
	if err := os.WriteFile(filepath.Join(dir, "brief.md"), []byte("# brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := m.StartChild(context.Background(), pid, ChildRequest{Provider: "fake-acp", Title: "Design", Prompt: "edit the design", Files: []string{"brief.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != childWorking || !isQuickChatDir(st.Folder, m.Launcher.environ()) {
		t.Fatalf("started: %+v", st)
	}
	defer os.RemoveAll(st.Folder)
	if b, _ := os.ReadFile(filepath.Join(st.Folder, "brief.md")); string(b) != "# brief" {
		t.Fatalf("file not copied: %q", b)
	}
	if c := parent.Info().Children; c == nil || c.Total != 1 {
		t.Fatalf("counts on the parent: %+v", c)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix, nil))
	if body := rec.Body.String(); !strings.Contains(body, pid) || strings.Contains(body, st.ID) {
		t.Fatalf("the chat list must hold the parent only: %d %.600s", rec.Code, body)
	}

	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix+"?background=1", nil))
	if !strings.Contains(rec.Body.String(), st.ID) {
		t.Fatal("its own Covey tools cannot find the background chat")
	}

	child, err := m.Get(st.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The fake agent asks for a permission: the owner answers, marked with the parent chat.
	waitUntil(t, func() bool { return child.childState() == childWaiting })
	waitUntil(t, func() bool { c := parent.Info().Children; return c != nil && c.Waiting == 1 })
	got, err := m.ReadChild(context.Background(), pid, st.ID, time.Second)
	if err != nil || got.State != childWaiting {
		t.Fatalf("read while it waits: %+v %v", got, err)
	}
	for _, i := range m.List() {
		if i.ID == pid && !i.NeedsAttention {
			t.Fatal("the parent row does not say the owner is needed")
		}
	}
	waitUntil(t, func() bool { return len(alertsOf(st.ID)) > 0 })
	if a := alertsOf(st.ID); len(a) != 1 || !strings.Contains(a[0].Info.ProviderName, "Portfolio") {
		t.Fatalf("the owner's alert does not name the parent chat: %+v", a)
	}
	var req Item
	for _, it := range child.Events(context.Background(), 0, 0).Items {
		if it.Request != nil && it.Request.State == "open" {
			req = it
		}
	}
	if err := m.Answer(st.ID, Answer{Request: req.ID, Choice: req.Request.Choices[0].ID}); err != nil {
		t.Fatal(err)
	}
	// Nobody waits on it, so the parent agent gets one message, not the reply itself.
	waitUntil(t, func() bool { return strings.Contains(userTexts(parent), "chat="+st.ID) })
	if a := alertsOf(st.ID); len(a) != 1 {
		t.Fatalf("the owner was alerted about a background chat's finished turn: %+v", a[1:])
	}
	got, err = m.ReadChild(context.Background(), pid, st.ID, 0)
	if err != nil || got.State != childDone || got.Reply == "" || len(got.Files) != 1 {
		t.Fatalf("read when done: %+v %v", got, err)
	}
	time.Sleep(4 * childGrace)
	if c := strings.Count(userTexts(parent), "chat="+st.ID); c != 1 {
		t.Fatalf("the parent was told %d times", c)
	}
}

func TestBackgroundChatLimits(t *testing.T) {
	m, _ := newTestManager(t)
	parent, dir := parentChat(t, m)
	pid := parent.Info().ID
	ctx := context.Background()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]ChildRequest{
		"no message":     {Provider: "fake-acp"},
		"unknown agent":  {Provider: "nope", Prompt: "x"},
		"other folder":   {Provider: "fake-acp", Prompt: "x", Folder: filepath.Dir(outside)},
		"parent folder":  {Provider: "fake-acp", Prompt: "x", Folder: ".."},
		"file outside":   {Provider: "fake-acp", Prompt: "x", Files: []string{outside}},
		"file by a link": {Provider: "fake-acp", Prompt: "x", Files: []string{"link.txt"}},
		"permissions":    {Provider: "fake-acp", Prompt: "x", Permissions: "yolo"},
	} {
		if st, err := m.StartChild(ctx, pid, req); err == nil {
			t.Fatalf("%s: accepted %+v", name, st)
		}
	}
	var ids []string
	for range maxChildren {
		st, err := m.StartChild(ctx, pid, ChildRequest{Provider: "fake-acp", Prompt: "hello", Folder: dir})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, st.ID)
	}
	if _, err := m.StartChild(ctx, pid, ChildRequest{Provider: "fake-acp", Prompt: "hello", Folder: dir}); err == nil {
		t.Fatal("more background chats than the limit")
	}
	if _, err := m.StartChild(ctx, ids[0], ChildRequest{Provider: "fake-acp", Prompt: "hello"}); err == nil {
		t.Fatal("a background chat started another one")
	}
	other, _ := parentChat(t, m)
	if _, err := m.ReadChild(ctx, other.Info().ID, ids[0], 0); err == nil {
		t.Fatal("another chat read it")
	}
	if _, err := m.TellChild(other.Info().ID, ids[0], "hi"); err == nil {
		t.Fatal("another chat wrote to it")
	}
	// Kept as a normal chat it is listed and survives its parent; the others go.
	if _, err := m.KeepChild(ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(pid); err != nil {
		t.Fatal(err)
	}
	if s, err := m.Get(ids[0]); err != nil || s.Info().Parent != "" {
		t.Fatalf("the kept chat went away: %v", err)
	}
	for _, id := range ids[1:] {
		if _, err := m.Get(id); err == nil {
			t.Fatal("a background chat outlived its parent")
		}
	}
}

func TestBackgroundChatPermissionsAreNeverWider(t *testing.T) {
	m, _ := newTestManager(t)
	claude, _ := m.provider("claude")
	codex, _ := m.provider("codex")
	agy, _ := m.provider("agy")
	for _, c := range []struct {
		parent, mode string
		p            Provider
		ask          bool
		want         string
	}{
		{"claude", "bypassPermissions", codex, false, "yolo"},
		{"claude", "bypassPermissions", agy, false, CoveyYOLO},
		{"claude", "bypassPermissions", codex, true, "ask"},
		{"claude", "bypassPermissions", claude, true, "default"},
		{"claude", "acceptEdits", claude, false, "acceptEdits"},
		{"claude", "acceptEdits", codex, false, "ask"},
		{"claude", "plan", codex, false, "read-only"},
		{"claude", "plan", claude, true, "plan"},
		{"codex", "read-only", claude, false, "plan"},
		{"codex", "auto", claude, false, "default"},
		{"codex", "yolo", claude, false, "bypassPermissions"},
		{"codex", "", agy, false, ""},
	} {
		if got := m.childMode(Info{Provider: c.parent, Mode: c.mode}, c.p, c.ask); got != c.want {
			t.Errorf("%s %q → %s (ask %t): %q, want %q", c.parent, c.mode, c.p.ID, c.ask, got, c.want)
		}
	}
}
