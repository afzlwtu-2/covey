// Tests CLI sessions: registration of a running process, the sign-in named by its config folder, YOLO terminal commands, persistence and pruning once the process ends.
package agentchat

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestRegisterCLISession(t *testing.T) {
	m, state := newTestManager(t)
	pid := os.Getpid()
	if _, err := m.RegisterCLI(CLIRegister{CLISession: CLISession{PID: pid, Provider: "nope"}}); err == nil {
		t.Fatal("unknown agent accepted")
	}
	if _, err := m.RegisterCLI(CLIRegister{CLISession: CLISession{PID: 1 << 30, Provider: "claude"}}); err == nil {
		t.Fatal("missing process accepted")
	}
	dir := m.signinDir("claude", "work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := m.RegisterCLI(CLIRegister{CLISession: CLISession{PID: pid, Provider: "claude", Cwd: "/tmp/proj", Permissions: CLIYOLO}, ConfigDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != CLIID(pid) || s.Account != "work" || s.AccountLabel != "work" || s.Title != "proj" || s.Permissions != CLIYOLO {
		t.Fatalf("registered %+v", s)
	}
	// A later registration adds the native session without losing the rest.
	s, err = m.RegisterCLI(CLIRegister{CLISession: CLISession{PID: pid, Provider: "claude", NativeID: "abc"}})
	if err != nil || s.NativeID != "abc" || s.Account != "work" || s.Cwd != "/tmp/proj" {
		t.Fatalf("update %+v %v", s, err)
	}
	if list := m.CLISessions(); len(list) != 1 || list[0].ID != s.ID {
		t.Fatalf("list %+v", list)
	}
	if st, err := m.CLIStatusOf(s.ID); err != nil || st.Session.ID != s.ID || st.Mode == "" {
		t.Fatalf("status %+v %v", st, err)
	}
	// A chat with the same native session shows as open in that terminal.
	info := Info{ID: "c1", Provider: "claude", NativeID: "abc"}
	if got := m.labelled([]Info{info})[0].InTerminal; got != s.ID {
		t.Fatalf("in_terminal %q", got)
	}
	// Covey refuses to run the chat meanwhile.
	m.mu.Lock()
	m.sessions["c1"] = &Session{info: info, m: m}
	m.mu.Unlock()
	if err := m.Prompt("c1", "hi"); !errors.Is(err, ErrBusy) {
		t.Fatalf("prompt while open in a terminal: %v", err)
	}
	m.mu.Lock()
	delete(m.sessions, "c1")
	m.mu.Unlock()
	// Saved for an agent restart.
	m2 := NewManager(state, m.Launcher)
	if list := m2.CLISessions(); len(list) != 1 || list[0].NativeID != "abc" {
		t.Fatalf("reloaded %+v", list)
	}
}

func TestCLISessionEndsWithItsProcess(t *testing.T) {
	m, _ := newTestManager(t)
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	if _, err := m.RegisterCLI(CLIRegister{CLISession: CLISession{PID: cmd.Process.Pid, Provider: "codex"}}); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if list := m.CLISessions(); len(list) != 0 {
		t.Fatalf("ended session still listed: %+v", list)
	}
}

func TestTerminalCommandYOLOAndChat(t *testing.T) {
	m, _ := newTestManager(t)
	out, err := m.TerminalCommandFor(context.Background(), TerminalRequest{Provider: "codex", NativeID: "t1", YOLO: true, Chat: "c9"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(out.Argv, "--dangerously-bypass-approvals-and-sandbox") || out.Env[EnvCLIPermissions] != CLIYOLO || out.Env[EnvCLIChat] != "c9" {
		t.Fatalf("command %+v", out)
	}
	if filepath.Base(out.Argv[0]) != "codex" && !slices.Contains(out.Argv, "codex") {
		t.Fatalf("argv %v", out.Argv)
	}
}
