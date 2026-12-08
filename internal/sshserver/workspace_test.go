// Tests that a paired device's terminal joins the host's running tmux or starts its default session.
package sshserver

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPickWorkspaceSessionPrefersTheLastUsedUserSession(t *testing.T) {
	out := strings.Join([]string{
		"$0\t100\t500\t0",
		"$1\t300\t300\twork",
		"$2\t900\t900\tcovey-ssh-7",
		"$3\t300\t400\tnotes",
		"bad line",
	}, "\n")
	if got := pickWorkspaceSession(out); got != "$3" {
		t.Fatalf("picked %q", got)
	}
	if got := pickWorkspaceSession("$x\t1\t1\tname"); got != "" {
		t.Fatalf("invalid id picked %q", got)
	}
}

func TestWorkspaceAttachJoinsRunningTmuxOrStartsSessionZero(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux host behaviour")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	t.Setenv("TMUX", "")
	old := lookSystemdRun
	lookSystemdRun = func() (string, error) { return "", errors.New("not in tests") }
	t.Cleanup(func() {
		lookSystemdRun = old
		_ = exec.Command("tmux", "kill-server").Run()
	})
	ctx := context.Background()
	home := t.TempDir()

	cmd, err := workspaceAttachCommand(ctx, "/bin/sh", home)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_id} #{session_name}").Output()
	if !strings.Contains(string(out), " 0\n") || cmd != "exec tmux attach-session -t '"+strings.Fields(string(out))[0]+"'" {
		t.Fatalf("first attach %q, sessions:\n%s", cmd, out)
	}

	// With the user's own session running, the terminal joins it and starts nothing new.
	_ = exec.Command("tmux", "kill-server").Run()
	// A server started right after kill-server can race the old one's exit.
	var started error
	for range 50 {
		if started = exec.Command("tmux", "new-session", "-d", "-s", "mine", "sleep 60").Run(); started == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if started != nil {
		t.Fatal(started)
	}
	id, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_id}").Output()
	cmd, err = workspaceAttachCommand(ctx, "/bin/sh", home)
	if err != nil || cmd != "exec tmux attach-session -t '"+strings.TrimSpace(string(id))+"'" {
		t.Fatalf("attach %q %v", cmd, err)
	}
	out, _ = exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output()
	if strings.TrimSpace(string(out)) != "mine" {
		t.Fatalf("sessions:\n%s", out)
	}
}
