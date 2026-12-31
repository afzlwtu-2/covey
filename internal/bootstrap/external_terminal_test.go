package bootstrap

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEmulatorPrefix(t *testing.T) {
	t.Setenv("TERMINAL", "")
	installed := map[string]bool{"alacritty": true, "xterm": true}
	look := func(name string) (string, error) {
		if installed[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("missing")
	}
	if got, _ := emulatorPrefix("", look); strings.Join(got, " ") != "alacritty -e" {
		t.Fatalf("default = %v", got)
	}
	if got, _ := emulatorPrefix("xterm -e", look); strings.Join(got, " ") != "xterm -e" {
		t.Fatalf("override = %v", got)
	}
	if _, err := emulatorPrefix("ghostty -e", look); err == nil {
		t.Fatal("missing override accepted")
	}
	t.Setenv("TERMINAL", "xterm")
	if got, _ := emulatorPrefix("", look); strings.Join(got, " ") != "xterm -e" {
		t.Fatalf("$TERMINAL = %v", got)
	}
	if got := mostRecent([]byte("10\tmain\n30\twork\n20\tother\n")); got != "work" {
		t.Fatalf("mostRecent = %q", got)
	}
}

// Uses a private tmux server (TMUX_TMPDIR) and a fake terminal, never the user's.
func TestOpenExternalTerminalUsesTmux(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	t.Setenv("HOME", dir)
	record := filepath.Join(dir, "launched")
	fake := filepath.Join(dir, "fake-term")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" >> "+record+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(tmuxBin, "kill-server").Run() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	first, err := OpenExternalTerminal(ctx, dir, ExternalTerminalRequest{Emulator: fake})
	if err != nil {
		t.Fatal(err)
	}
	if first.Session != "0" || first.ShownIn != "new_terminal" || !strings.HasPrefix(first.Window, "@") {
		t.Fatalf("first = %+v", first)
	}
	second, err := OpenExternalTerminal(ctx, dir, ExternalTerminalRequest{Emulator: fake})
	if err != nil {
		t.Fatal(err)
	}
	if second.Session != "0" || second.Window == first.Window {
		t.Fatalf("second = %+v", second)
	}
	out, err := exec.Command(tmuxBin, "list-windows", "-t", "=0", "-F", "#{window_id}").Output()
	if err != nil || strings.Count(strings.TrimSpace(string(out)), "\n") != 1 {
		t.Fatalf("windows = %q, %v", out, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, _ := os.ReadFile(record)
		if strings.Count(string(data), "attach-session -t =0") == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal launches = %q", data)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Passing Dir (including '#' in its name) starts the tmux window in that folder.
	project := filepath.Join(dir, "proj#1")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	third, err := OpenExternalTerminal(ctx, dir, ExternalTerminalRequest{Dir: project, Emulator: fake})
	if err != nil {
		t.Fatalf("OpenExternalTerminal with dir: %v", err)
	}
	// tmux answers before the window's shell has entered the folder.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		panePath, err := exec.Command(tmuxBin, "display-message", "-p", "-t", third.Window, "#{pane_current_path}").Output()
		if err != nil {
			t.Fatalf("display-message: %v", err)
		}
		got := strings.TrimSpace(string(panePath))
		if got == project {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pane_current_path = %q, want %q", got, project)
		}
	}
	if _, err := OpenExternalTerminal(ctx, dir, ExternalTerminalRequest{Dir: filepath.Join(dir, "missing"), Emulator: fake}); err == nil {
		t.Fatal("expected error for missing directory")
	}
}
