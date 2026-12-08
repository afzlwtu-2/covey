// Keeps every server test away from the developer's own tmux: Agent SSH workspaces join the
// host's default tmux, and $TMUX (set inside a tmux pane) would point them at the real server.
package server

import (
	"os"
	"os/exec"
	"testing"
)

func TestMain(m *testing.M) {
	sockets, err := os.MkdirTemp("", "covey-server-test-tmux-")
	if err != nil {
		panic(err)
	}
	_ = os.Unsetenv("TMUX")
	_ = os.Unsetenv("TMUX_PANE")
	_ = os.Setenv("TMUX_TMPDIR", sockets)
	code := m.Run()
	_ = exec.Command("tmux", "kill-server").Run() // the private server, if a test started one
	_ = os.RemoveAll(sockets)
	os.Exit(code)
}
