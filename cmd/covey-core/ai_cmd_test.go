// Tests `covey ai` against a real chat manager: the picker fits 40 columns (paths keep their last folder), a saved session continues in its own folder, --new drops the resume part, and list prints without asking.
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"covey/internal/agentchat"
)

func TestAICommand(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-ai-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)
	home := t.TempDir()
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
	deep := filepath.Join(home, "Projects", "mine", "a-rather-long-folder-name", "covey")
	other := filepath.Join(home, "x", "gymfi")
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

	m := agentchat.NewManager(state, &agentchat.Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }})
	m.NoKeeper = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: m.Handler()}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	t.Chdir(deep)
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
