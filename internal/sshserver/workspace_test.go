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

	peer := strings.Repeat("ab", 32)
	cmd, err := workspaceAttachCommand(ctx, "/bin/sh", home, peer)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_id} #{session_name}").Output()
	if !strings.Contains(string(out), " 0\n") || cmd != "exec env COVEY_WORKSPACE_PEER='"+peer+"' tmux attach-session -t '"+strings.Fields(string(out))[0]+"'" {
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
	cmd, err = workspaceAttachCommand(ctx, "/bin/sh", home, peer)
	if err != nil || cmd != "exec env COVEY_WORKSPACE_PEER='"+peer+"' tmux attach-session -t '"+strings.TrimSpace(string(id))+"'" {
		t.Fatalf("attach %q %v", cmd, err)
	}
	out, _ = exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output()
	if strings.TrimSpace(string(out)) != "mine" {
		t.Fatalf("sessions:\n%s", out)
	}
}

func TestWorkspaceDirectoriesFollowThePeersOwnClient(t *testing.T) {
	old := clientPeer
	clientPeer = func(pid int) string {
		switch pid {
		case 10, 12:
			return "phone"
		case 11:
			return "tablet"
		}
		return ""
	}
	t.Cleanup(func() { clientPeer = old })
	out := strings.Join([]string{
		"P%1\t/home/u",
		"P%2\t/home/u/projects/covey",
		"P%3\t/tmp",
		"L10\t%2\t100", // the phone's older client
		"L11\t%3\t300", // another device
		"L12\t%1\t200", // the phone's newest client
		"L13\t%3\t900", // the owner's own terminal
		"D%3",
		"",
	}, "\n")
	if got := workspaceDirectories(out, "phone"); got.Current != "/home/u" || len(got.Paths) != 3 {
		t.Fatalf("phone: %+v", got)
	}
	if got := workspaceDirectories(out, "laptop"); got.Current != "/tmp" {
		t.Fatalf("without a client of its own tmux's current pane counts: %+v", got)
	}
}
