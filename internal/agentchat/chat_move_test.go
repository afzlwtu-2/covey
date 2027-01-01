// Tests moving a chat to another project: its agent goes on in the new folder and hears of it once, its requests and answers go along, and a chat that is busy or tied to its folder stays.
package agentchat

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatMovesToAnotherProject(t *testing.T) {
	m, _ := newTestManager(t)
	from, to := t.TempDir(), t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: from, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	idle := func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "Hello world")
	}
	first, _ := waitFor(t, m, info.ID, "first turn", idle)
	other := newSession(m, Info{ID: "other", Provider: "claude", Title: "Other", Cwd: from, Status: StatusSleeping})
	m.registerChat(other)
	there := newSession(m, Info{ID: "there", Provider: "claude", Title: "There", Cwd: to, Status: StatusSleeping})
	m.registerChat(there)
	add := func(chat, title string) {
		t.Helper()
		if code, _, body := requestsCall(t, m, "POST", "/sessions/"+chat+"/requests", `{"agent":true,"items":[{"title":"`+title+`"}]}`, ""); code != 200 {
			t.Fatal(body)
		}
	}
	add("there", "Theirs")
	add(info.ID, "Mine")
	add("other", "Stays")

	moved, err := m.MoveChat(info.ID, to+"/")
	if err != nil {
		t.Fatal(err)
	}
	if moved.Cwd != to || moved.NativeID != first.NativeID || moved.Live || moved.Moved == nil || moved.Moved.From != from {
		t.Fatalf("moved: %+v", moved)
	}
	titles := func(chat string) (out []string) {
		for _, r := range m.TrackedRequests(requestScope(mustInfo(t, m, chat))).Items {
			out = append(out, r.Title)
		}
		return out
	}
	if a, b := strings.Join(titles("there"), ","), strings.Join(titles("other"), ","); a != "Theirs,Mine" || b != "Stays" {
		t.Fatalf("requests: new project %q, old project %q", a, b)
	}
	l := m.TrackedRequests(requestScope(moved))
	if l.Items[0].ID == l.Items[1].ID {
		t.Fatalf("two requests share number %d", l.Items[0].ID)
	}
	if c := mustInfo(t, m, "there").Requests; c == nil || c.Open != 2 || moved.Requests == nil || moved.Requests.Open != 2 {
		t.Fatalf("counts: %+v %+v", c, moved.Requests)
	}
	// The same folder again changes nothing.
	if again, err := m.MoveChat(info.ID, to); err != nil || again.Moved.At != moved.Moved.At {
		t.Fatalf("same folder: %+v %v", again.Moved, err)
	}

	if err := m.Prompt(info.ID, "where are we"); err != nil {
		t.Fatal(err)
	}
	got, items := waitFor(t, m, info.ID, "told", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findTextContains(items, KindText, "TOLD ")
	})
	if got.Moved != nil || got.Cwd != to || !findTextContains(items, KindText, "moved this chat from "+from+" to "+to) ||
		!findTextContains(items, KindText, "chat ID "+info.ID) || findTextContains(items, KindText, "could not reopen") {
		t.Fatalf("after the move: %+v\n%+v", got.Moved, items)
	}
	if !findText(items, KindUser, "where are we") || !findText(items, KindUser, "hello") {
		t.Fatal("the chat's messages changed")
	}
}

// An agent that keeps sessions by folder starts a new one and is told to read the conversation.
func TestMovedChatGoesOnWhenTheAgentCannotReopenItsSession(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "first turn", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "Hello world")
	})
	to := filepath.Join(t.TempDir(), "cannot-reopen")
	if err := os.Mkdir(to, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.MoveChat(info.ID, to); err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "where are we"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "told", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findTextContains(items, KindText, "could not reopen your session")
	})
}

func TestQuickChatBecomesAProjectChat(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "q", Provider: "claude", Title: "Quick", Cwd: t.TempDir(), Quick: true, Status: StatusSleeping})
	m.registerChat(s)
	if code, _, body := requestsCall(t, m, "POST", "/sessions/q/requests", `{"agent":true,"items":[{"title":"Keep me"}]}`, ""); code != 200 {
		t.Fatal(body)
	}
	// As the app asks for it.
	code, _, body := requestsCall(t, m, "POST", "/sessions/q/move", `{"cwd":"`+t.TempDir()+`"}`, "")
	got := s.Info()
	if code != 200 || !strings.Contains(body, got.Cwd) || got.Quick || got.Moved != nil || got.Requests == nil || got.Requests.Open != 1 || !strings.HasPrefix(requestScope(got), "dir:") {
		t.Fatalf("%d %s %+v", code, body, got)
	}
}

func TestChatsThatCannotMove(t *testing.T) {
	m, _ := newTestManager(t)
	dir, to := t.TempDir(), t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	for _, bad := range []string{"", "relative/dir", filepath.Join(dir, "missing"), file, home} {
		m.registerChat(newSession(m, Info{ID: "x", Provider: "claude", Cwd: dir, Status: StatusSleeping}))
		if got, err := m.MoveChat("x", bad); !errors.Is(err, ErrBadRequest) || got.Cwd != "" {
			t.Errorf("to %q: %v", bad, err)
		}
	}
	for name, c := range map[string]struct {
		set  func(*Info)
		want error
	}{
		"working":     {func(i *Info) { i.Status = StatusWorking }, ErrBusy},
		"starting":    {func(i *Info) { i.Status = StatusStarting }, ErrBusy},
		"background":  {func(i *Info) { i.Background = 1 }, ErrBusy},
		"queued":      {func(i *Info) { i.Queued = 1 }, ErrBusy},
		"child works": {func(i *Info) { i.Children = &ChildCounts{Total: 1, Working: 1} }, ErrBusy},
		"child":       {func(i *Info) { i.Parent = "p" }, ErrBadRequest},
		"handed over": {func(i *Info) { i.Next = "n" }, ErrBadRequest},
		"worktree":    {func(i *Info) { i.Worktree = dir }, ErrBadRequest},
	} {
		info := Info{ID: "y", Provider: "claude", Cwd: dir, Status: StatusIdle}
		c.set(&info)
		s := newSession(m, info)
		m.registerChat(s)
		if _, err := m.MoveChat("y", to); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if s.Info().Cwd != dir {
			t.Errorf("%s: the folder changed", name)
		}
	}
}
