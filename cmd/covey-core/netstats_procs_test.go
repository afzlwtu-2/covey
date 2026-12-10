// Tests that the terminal process list finds programs under a tmux server and skips others.
package main

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestTmuxTerminalPIDs(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	socket := "covey-test-" + strconv.Itoa(os.Getpid())
	if err := exec.Command("tmux", "-L", socket, "-f", "/dev/null", "new-session", "-d", "sleep 30").Run(); err != nil {
		t.Skip("tmux cannot start here:", err)
	}
	defer exec.Command("tmux", "-L", socket, "kill-server").Run()
	var pids map[int]bool
	var sleeper int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		out, _ := exec.Command("tmux", "-L", socket, "list-panes", "-F", "#{pane_pid}").Output()
		sleeper, _ = strconv.Atoi(string(out[:max(len(out)-1, 0)]))
		pids = tmuxTerminalPIDs(socket)
		if sleeper > 0 && pids[sleeper] {
			break
		}
	}
	if sleeper == 0 || !pids[sleeper] {
		t.Fatalf("pane process %d not found in %v", sleeper, pids)
	}
	if pids[os.Getpid()] {
		t.Fatal("a process outside the terminal was listed")
	}
}

func TestLoopbackPeer(t *testing.T) {
	for peer, want := range map[string]bool{
		"127.0.0.1:443": true, "[::1]:22": true, "10.0.0.2:22": false,
		"[2001:db8::1]:443": false, "[::ffff:127.0.0.1]:80": true,
	} {
		if got := loopbackPeer(peer); got != want {
			t.Errorf("%s = %v", peer, got)
		}
	}
}
