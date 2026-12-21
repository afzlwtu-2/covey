// Tests `covey ai` against a real chat manager: the picker fits 40 columns (paths keep their last folder), a saved session continues in its own folder, --new drops the resume part, list prints without asking, and the full-screen list opens, starts and refuses chats as it says.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"covey/internal/agentchat"
)

// aiFixture runs a chat manager with stand-ins for Claude Code and Codex and two saved
// Claude sessions, one in a deep folder (the working directory) and one in another.
func aiFixture(t *testing.T) (state, home, deep, other string, m *agentchat.Manager) {
	t.Helper()
	state, err := os.MkdirTemp("/tmp", "covey-ai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	home = t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("COVEY_CHAT_ID", "")
	t.Setenv("COVEY_SECRET_GRANT", "")
	// Stand-ins for Claude Code and Codex: "true" is installed everywhere; their terminal
	// command is echo, so the test sees what would run.
	prov := []agentchat.Provider{
		{ID: "claude", Name: "Claude Code", Protocol: agentchat.ProtoClaude, Command: []string{"true"}, Terminal: []string{"echo", "CLAUDE", "--resume", "{id}"}},
		{ID: "codex", Name: "Codex", Protocol: agentchat.ProtoACP, Command: []string{"true"}, Terminal: []string{"echo", "CODEX", "resume", "{id}"}},
	}
	b, _ := json.Marshal(prov)
	_ = os.MkdirAll(filepath.Dir(agentchat.CustomProvidersFile(state)), 0o700)
	if err := os.WriteFile(agentchat.CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// Two saved Claude sessions: one in a deep folder, one in another.
	deep = filepath.Join(home, "Projects", "mine", "a-rather-long-folder-name", "covey")
	other = filepath.Join(home, "x", "gymfi")
	for _, d := range []string{deep, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeTranscript := func(id, cwd, prompt string, age time.Duration) {
		dir := filepath.Join(home, ".claude", "projects", strings.ReplaceAll(cwd, "/", "-"))
		_ = os.MkdirAll(dir, 0o700)
		p := filepath.Join(dir, id+".jsonl")
		line, _ := json.Marshal(map[string]any{"type": "user", "cwd": cwd, "message": map[string]any{"content": prompt}})
		if err := os.WriteFile(p, append(line, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		_ = os.Chtimes(p, at, at)
	}
	writeTranscript("11111111-aaaa", deep, "Fix the pairing bug where the phone shows the wrong fingerprint after a restart", 2*time.Hour)
	writeTranscript("22222222-bbbb", other, "Release notes", 3*24*time.Hour)

	m = agentchat.NewManager(state, &agentchat.Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }})
	m.NoKeeper = true
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go m.Run(ctx)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: m.Handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	t.Chdir(deep)
	return state, home, deep, other, m
}

func TestAICommand(t *testing.T) {
	state, _, deep, _, m := aiFixture(t)
	run := func(input string, args ...string) (string, string, int) {
		t.Helper()
		var shown strings.Builder
		var code int
		ran, err := captureStdout(t, func() error {
			var err error
			code, err = aiRun(state, args, strings.NewReader(input), &shown, input != "", 40, 24, false)
			return err
		})
		if err != nil {
			t.Fatalf("covey ai %v: %v", args, err)
		}
		for _, l := range strings.Split(shown.String(), "\n") {
			// Piped answers are not echoed, so what follows a prompt shares its line here; a
			// terminal moves to the next line when the owner presses Enter.
			if _, after, ok := strings.Cut(l, "]: "); ok {
				l = after
			}
			if n := utf8.RuneCountInString(l); n > 40 {
				t.Errorf("line wider than 40 columns (%d): %q", n, l)
			}
		}
		return shown.String(), ran, code
	}

	// The home list shows this folder's sessions; 1 continues the saved one in its folder.
	shown, ran, code := run("1\n")
	if code != 0 || !strings.Contains(ran, "CLAUDE --resume 11111111-aaaa") {
		t.Fatalf("resume: code %d ran %q\n%s", code, ran, shown)
	}
	for _, want := range []string{"Covey agents", "…/a-rather-long-folder-name/covey", " n  New chat here", "Fix the pairing bug", "2h", " a  All folders (2)", "Continuing Claude Code"} {
		if !strings.Contains(shown, want) {
			t.Errorf("home lacks %q:\n%s", want, shown)
		}
	}
	// All folders shows each session's folder, keeping its last folder visible.
	shown, ran, _ = run("a\n2\n")
	if !strings.Contains(ran, "CLAUDE --resume 22222222-bbbb") || !strings.Contains(shown, "~/x/gymfi") || !strings.Contains(shown, "3d") {
		t.Fatalf("all folders: ran %q\n%s", ran, shown)
	}
	// New chat: pick the agent; it starts in YOLO with the agent's own flag, without asking.
	shown, ran, _ = run("n\n1\n")
	if strings.TrimSpace(ran) != "CLAUDE --dangerously-skip-permissions" {
		t.Fatalf("new by default: %q\n%s", ran, shown)
	}
	for _, want := range []string{" 1  Claude Code", " 2  Codex"} {
		if !strings.Contains(shown, want) {
			t.Errorf("new chat lacks %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "Permissions") {
		t.Errorf("new chat still asks for permissions:\n%s", shown)
	}
	// --ask keeps the approval prompts.
	if _, ran, _ = run("", "claude", "--new", "--ask"); strings.TrimSpace(ran) != "CLAUDE" {
		t.Fatalf("--ask: %q", ran)
	}
	// An agent CLI running in another terminal is listed but not opened twice.
	if _, err := m.RegisterCLI(agentchat.CLIRegister{CLISession: agentchat.CLISession{PID: os.Getpid(), Provider: "codex", Cwd: deep, Title: "Busy elsewhere"}}); err != nil {
		t.Fatal(err)
	}
	shown, ran, _ = run("1\n")
	if ran != "" || !strings.Contains(shown, "Busy elsewhere") || !strings.Contains(shown, "terminal") || !strings.Contains(shown, "running in another") {
		t.Fatalf("running CLI: ran %q\n%s", ran, shown)
	}
	// Without a terminal: flags only.
	if _, ran, _ = run("", "codex", "--new"); strings.TrimSpace(ran) != "CODEX --dangerously-bypass-approvals-and-sandbox" {
		t.Fatalf("codex --new: %q", ran)
	}
	if _, ran, _ = run("", "cl", "--last"); !strings.Contains(ran, "11111111-aaaa") {
		t.Fatalf("--last: %q", ran)
	}
	if _, err := aiRun(state, []string{"claude"}, strings.NewReader(""), &strings.Builder{}, false, 40, 24, false); err == nil {
		t.Fatal("no session flag without a terminal should ask for one")
	}
	if _, err := aiRun(state, []string{"nope", "--new"}, strings.NewReader(""), &strings.Builder{}, false, 40, 24, false); err == nil || !strings.Contains(err.Error(), "claude, codex") {
		t.Fatalf("unknown agent: %v", err)
	}
	// q quits without running anything.
	if _, ran, code = run("q\n"); ran != "" || code != 0 {
		t.Fatalf("quit: %q %d", ran, code)
	}
	shown, _, _ = run("", "list", "--all")
	if !strings.Contains(shown, "Release notes") || !strings.Contains(shown, "22222222-bbbb") {
		t.Fatalf("list: %s", shown)
	}
}

// syncBuffer is a screen tests can read while the list draws on it.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestAgentsScreen(t *testing.T) {
	state, home, deep, _, m := aiFixture(t)
	defer func(d time.Duration) { messageTime = d }(messageTime)
	messageTime = 300 * time.Millisecond
	pr, pw := io.Pipe()
	defer pw.Close()
	shown := &syncBuffer{}
	ui := &aiUI{c: newChatClient(state, 30), in: bufio.NewReader(pr), out: shown, width: 40, height: 16, cwd: deep, home: home}
	var ov aiOverview
	if err := ui.c.call("", http.MethodGet, agentchat.Prefix, nil, &ov); err != nil {
		t.Fatal(err)
	}
	agents := terminalAgents(ov.Providers)
	var mu sync.Mutex
	enters, leaves := 0, 0
	sio := screenIO{
		enter: func() error { mu.Lock(); enters++; mu.Unlock(); return nil },
		leave: func() { mu.Lock(); leaves++; mu.Unlock() },
		size:  func() (int, int) { return 40, 16 },
	}
	// waitFor waits until the screen has drawn want after mark, and returns where it ends.
	waitFor := func(mark int, want string) int {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if i := strings.Index(shown.String()[mark:], want); i >= 0 {
				return mark + i + len(want)
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("the screen never showed %q:\n%s", want, stripANSI(shown.String()[mark:]))
		return 0
	}
	keys := func(k string) {
		if _, err := pw.Write([]byte(k)); err != nil {
			t.Fatal(err)
		}
	}
	// waitChat waits until the agent runs a chat the screen started.
	waitChat := func(match func(agentchat.Info) bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			for _, c := range m.List() {
				if match(c) {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("no such chat started: %+v", m.List())
	}
	done := make(chan error, 1)
	ran, err := captureStdout(t, func() error {
		go func() { done <- ui.agentsScreen(ov, agents, sio) }()
		mark := waitFor(0, "Fix the pairing bug")
		for _, frame := range strings.Split(shown.String(), "\x1b[H") {
			for _, line := range strings.Split(frame, "\r\n") {
				if n := textWidth(stripANSI(line)); n > 40 {
					t.Errorf("line wider than 40 columns (%d): %q", n, line)
				}
			}
		}
		// New chat, Down to this folder, Down to its saved session, Enter: it continues as a
		// Covey chat on the chat screen, without leaving the screen.
		keys("\x1b[B")
		keys("\x1b[B")
		mark = waitFor(mark, "Saved · Claude")
		keys("\r")
		mark = waitFor(mark, "Claude · covey")
		mark = waitFor(mark, "tab menu")
		waitChat(func(c agentchat.Info) bool {
			return c.Provider == "claude" && c.NativeID == "11111111-aaaa" && c.Cwd == deep
		})
		keys("\x04") // Ctrl-D on an empty box goes back to the list
		mark = waitFor(mark, "type to search")
		// The other folder's saved session opens in its own CLI from Tab's menu.
		keys("gym")
		mark = waitFor(mark, "Release notes")
		keys("\t")
		mark = waitFor(mark, "Open in Claude Code's own CLI")
		keys("5") // 1 New chat, 2 New quick chat, 3 Accounts & limits, 4 Pin folder, 5 Open in CLI
		mark = waitFor(mark, "Continuing Claude Code")
		mark = waitFor(mark, "esc clear")
		keys("\x15") // Ctrl-U clears the search
		// New chat: Home, Enter, pick Agent -> Codex in the New chat menu, then Start chat.
		keys("\x1b[H")
		keys("\r")
		mark = waitFor(mark, "Start chat")
		keys("3") // Agent
		mark = waitFor(mark, "Codex")
		keys("2") // Codex
		mark = waitFor(mark, "Start chat")
		keys("1") // Start chat
		mark = waitFor(mark, "Codex · covey")
		mark = waitFor(mark, "Codex…")
		waitChat(func(c agentchat.Info) bool { return c.Provider == "codex" && c.Cwd == deep })
		keys("\x04")
		mark = waitFor(mark, "type to search")
		// A CLI running in another terminal is refused on the screen itself.
		if _, err := m.RegisterCLI(agentchat.CLIRegister{CLISession: agentchat.CLISession{PID: os.Getpid(), Provider: "codex", Cwd: deep, Title: "Busy elsewhere"}}); err != nil {
			t.Fatal(err)
		}
		keys("\x12") // Ctrl-R refreshes
		mark = waitFor(mark, "Busy elsewhere")
		keys("busy")
		waitFor(mark, "Busy elsewhere")
		keys("\r")
		mark = waitFor(mark, "running in another")
		// The message goes by itself and the keys come back.
		mark = waitFor(mark, "esc clear")
		// Tab's menu switches the agents to the other interaction mode (second to last).
		var dm struct{ Mode string }
		_ = ui.c.call("", http.MethodGet, agentchat.Prefix+"/mode", nil, &dm)
		want := agentchat.ModeAttended
		if dm.Mode == agentchat.ModeAttended {
			want = agentchat.ModeUnattended
		}
		keys("\t")
		mark = waitFor(mark, "Switch agents to "+want)
		keys("\x1b[F")
		keys("\x1b[A")
		keys("\r")
		mark = waitFor(mark, "esc clear")
		deadline := time.Now().Add(5 * time.Second)
		for ui.c.call("", http.MethodGet, agentchat.Prefix+"/mode", nil, &dm) == nil && dm.Mode != want && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if dm.Mode != want {
			t.Errorf("mode after the menu: %q", dm.Mode)
		}
		keys("\x03")
		return <-done
	})
	if !errors.Is(err, errQuit) {
		t.Fatalf("screen: %v", err)
	}
	if !strings.Contains(ran, "CLAUDE --resume 22222222-bbbb") || strings.Contains(ran, "CODEX") {
		t.Fatalf("ran %q", ran)
	}
	if enters != 2 || leaves != 2 {
		t.Fatalf("entered the screen %d times and left %d times", enters, leaves)
	}
}
