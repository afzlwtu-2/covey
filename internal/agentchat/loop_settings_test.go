// Tests a chat's loop settings: its own message after each turn, the LOOP-DONE line and `covey chat loop-done` that stop it and call the owner, the retry limit and Stop retrying, the settings kept for new chats, and the instruction files a chat's agent reads.
package agentchat

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoopMessageAndDoneLineCallTheOwner(t *testing.T) {
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var notes []Notice
	m.OnNotice = func(n Notice) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	// The chat's own message goes out after each turn, with the instructions the first time.
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hello", Loop: true, LoopPrompt: "next task please"})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "loop message", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Kind == KindUser && strings.HasPrefix(it.Text, "next task please") {
				return true
			}
		}
		return false
	})
	var first string
	for _, it := range items {
		if it.Kind == KindUser && strings.HasPrefix(it.Text, "next task please") {
			first = it.Text
			break
		}
	}
	if !strings.Contains(first, LoopDoneWord+":") || !strings.Contains(first, "covey chat loop-done") {
		t.Fatalf("first loop message: %q", first)
	}
	off := false
	_, _ = m.Configure(info.ID, ConfigRequest{Loop: &off})

	// A LOOP-DONE line stops the loop and rings (the default).
	info, err = m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "wrap up", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := waitFor(t, m, info.ID, "done line", func(i Info, _ []Item) bool { return !i.Loop && i.LoopNote != "" })
	if !strings.Contains(got.LoopNote, "the release is out") {
		t.Fatalf("note %q", got.LoopNote)
	}
	mu.Lock()
	last := notes[len(notes)-1]
	mu.Unlock()
	if last.Kind != NoticeLoop || !last.Urgent || last.Chat == nil || last.Chat.ID != info.ID {
		t.Fatalf("notice: %#v", last)
	}
	// "Notify once" asks for an ordinary alert.
	info, err = m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "wrap up", Loop: true, LoopAlert: LoopAlertNotify})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "done line", func(i Info, _ []Item) bool { return !i.Loop && i.LoopNote != "" })
	mu.Lock()
	last = notes[len(notes)-1]
	mu.Unlock()
	if last.Urgent {
		t.Fatalf("notify once rang: %#v", last)
	}
	if _, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), LoopAlert: "siren"}); err == nil {
		t.Fatal("bad loop_alert accepted")
	}
}

func TestLoopDoneFromTheAgentsCommand(t *testing.T) {
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var notes []Notice
	m.OnNotice = func(n Notice) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "idle", func(i Info, _ []Item) bool { return i.Status == StatusIdle })
	s, _ := m.Get(info.ID)
	// Between turns: the loop stops at once.
	s.update(func(i *Info) { i.Loop = true })
	got, err := m.LoopDone(info.ID, "queue is empty")
	if err != nil || got.Loop || !strings.Contains(got.LoopNote, "queue is empty") {
		t.Fatalf("%v %#v", err, got)
	}
	mu.Lock()
	if len(notes) != 1 || !notes[0].Urgent {
		t.Fatalf("notices: %#v", notes)
	}
	mu.Unlock()
	// During a turn: kept for the turn's end.
	s.update(func(i *Info) { i.Loop, i.Status = true, StatusWorking })
	if got, _ := m.LoopDone(info.ID, "later"); !got.Loop {
		t.Fatal("stopped mid-turn")
	}
	s.update(func(i *Info) { i.Status = StatusIdle })
	if why, ok := m.loopDone(s); !ok || !strings.Contains(why, "later") {
		t.Fatalf("signal not read at the turn's end: %q", why)
	}
}

func TestRetryLimitAndStopRetrying(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{30 * time.Second}
	t.Cleanup(func() { retryDelays = old })
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var notes []Notice
	m.OnNotice = func(n Notice) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	lastNote := func(id string) (Notice, bool) {
		mu.Lock()
		defer mu.Unlock()
		for i := len(notes) - 1; i >= 0; i-- {
			if notes[i].Chat != nil && notes[i].Chat.ID == id {
				return notes[i], true
			}
		}
		return Notice{}, false
	}
	none := 0
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "overload please", RetryLimit: &none})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "no retries", func(i Info, items []Item) bool {
		return findText(items, KindNotice, "automatic retries are off") && i.Status == StatusIdle
	})
	// Without the loop, errors that outlast the retries notify once by default...
	if n, ok := lastNote(info.ID); !ok || n.Urgent {
		t.Fatalf("default error alert: %#v %v", n, ok)
	}
	// ...and ring when the chat's error alert says so, apart from its loop alert.
	ring := LoopAlertRing
	info, err = m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "overload please", RetryLimit: &none,
		RetryAlert: ring, LoopAlert: LoopAlertNotify})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "no retries, ring", func(i Info, items []Item) bool {
		return findText(items, KindNotice, "automatic retries are off") && i.Status == StatusIdle
	})
	if n, ok := lastNote(info.ID); !ok || !n.Urgent {
		t.Fatalf("ring error alert: %#v %v", n, ok)
	}
	if _, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), RetryAlert: "siren"}); err == nil {
		t.Fatal("retry_alert siren accepted")
	}
	two := 2
	info, err = m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "overload please", RetryLimit: &two})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := waitFor(t, m, info.ID, "retry pending", func(i Info, _ []Item) bool { return i.Retrying == 1 && i.RetryAt > 0 })
	if got.RetryLimit == nil || *got.RetryLimit != 2 {
		t.Fatalf("limit: %#v", got.RetryLimit)
	}
	got, err = m.StopRetry(info.ID)
	if err != nil || got.Retrying != 0 {
		t.Fatalf("%v %#v", err, got)
	}
	_, items := waitFor(t, m, info.ID, "stopped", func(i Info, items []Item) bool { return findText(items, KindNotice, "You stopped the retries") })
	for _, it := range items {
		if it.Kind == KindUser && it.Text == "continue" {
			t.Fatal("a retry went out after Stop retrying")
		}
	}
	if _, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), RetryLimit: ptrInt(99)}); err == nil {
		t.Fatal("retry_limit 99 accepted")
	}
}

func ptrInt(n int) *int { return &n }

func TestNewChatsKeepTheLastLoopSettings(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	msg, alert, three := "go on with PROGRESS.md", LoopAlertNotify, 3
	if _, err := m.Configure(info.ID, ConfigRequest{LoopPrompt: &msg, LoopAlert: &alert, RetryLimit: &three, Remember: true}); err != nil {
		t.Fatal(err)
	}
	next, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if next.LoopPrompt != msg || next.LoopAlert != alert || next.RetryLimit == nil || *next.RetryLimit != 3 {
		t.Fatalf("new chat: %#v", next)
	}
	// Without Remember the defaults stay.
	other := "something else"
	if _, err := m.Configure(next.ID, ConfigRequest{LoopPrompt: &other}); err != nil {
		t.Fatal(err)
	}
	if m.Settings().Loop.Prompt != msg {
		t.Fatalf("defaults changed: %#v", m.Settings().Loop)
	}
	// Keeping the retry settings leaves the loop defaults alone, and the other way round.
	ring, five := LoopAlertRing, 5
	if _, err := m.Configure(next.ID, ConfigRequest{RetryLimit: &five, RetryAlert: &ring, Remember: true}); err != nil {
		t.Fatal(err)
	}
	d := m.Settings().Loop
	if d.Prompt != msg || d.Alert != alert || d.RetryLimit == nil || *d.RetryLimit != 5 || d.RetryAlert != ring {
		t.Fatalf("retry defaults: %#v", d)
	}
	if _, err := m.Configure(next.ID, ConfigRequest{LoopPrompt: &other, Remember: true}); err != nil {
		t.Fatal(err)
	}
	if d := m.Settings().Loop; d.Prompt != other || *d.RetryLimit != 5 || d.RetryAlert != ring {
		t.Fatalf("loop defaults: %#v", d)
	}
}

func TestInstructionFilesPerAgent(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".claude", "CLAUDE.md"), "Read @~/extra.md too. Not `@ignored.md`.\n```\n@fenced.md\n```\n")
	write(filepath.Join(home, "extra.md"), "extra rules")
	write(filepath.Join(home, ".codex", "AGENTS.md"), "codex global")
	write(filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main")
	write(filepath.Join(root, "AGENTS.md"), "repo rules")
	write(filepath.Join(root, "sub", "CLAUDE.md"), "sub rules")
	cwd := filepath.Join(root, "sub")

	paths := func(in Instructions) []string {
		var out []string
		for _, f := range in.Files {
			out = append(out, f.Scope+":"+strings.TrimPrefix(strings.TrimPrefix(f.Path, home), root))
		}
		return out
	}
	claude := findInstructions(rulesFor(Provider{ID: "claude", Protocol: ProtoClaude}), home, cwd)
	if got := strings.Join(paths(claude), " "); got != "user:/.claude/CLAUDE.md import:/extra.md project:/AGENTS.md project:/sub/CLAUDE.md" {
		t.Fatalf("claude: %s", got)
	}
	if claude.Files[1].Text != "extra rules" || claude.Note == "" {
		t.Fatalf("%#v", claude.Files[1])
	}
	codex := findInstructions(rulesFor(Provider{ID: "codex", Protocol: ProtoCodex}), home, cwd)
	if got := strings.Join(paths(codex), " "); got != "user:/.codex/AGENTS.md project:/AGENTS.md" {
		t.Fatalf("codex: %s", got)
	}
	// AGENTS.override.md wins over AGENTS.md in the same folder.
	write(filepath.Join(root, "AGENTS.override.md"), "override")
	codex = findInstructions(rulesFor(Provider{ID: "codex", Protocol: ProtoCodex}), home, cwd)
	if got := strings.Join(paths(codex), " "); got != "user:/.codex/AGENTS.md project:/AGENTS.override.md" {
		t.Fatalf("codex override: %s", got)
	}
	// Outside a repository, Codex reads the folder itself only.
	plain := t.TempDir()
	write(filepath.Join(plain, "AGENTS.md"), "here")
	codex = findInstructions(rulesFor(Provider{ID: "codex", Protocol: ProtoCodex}), home, plain)
	if len(codex.Files) != 2 || codex.Files[1].Text != "here" {
		t.Fatalf("outside a repository: %#v", codex.Files)
	}
}
