// Stopping an agent process gently: it exits at the end of its input and closes its MCP servers' input so they can clean up; signals come only when it does not.
package agentchat

import (
	"os/exec"
	"syscall"
	"time"
)

// stopGrace is how long a stopping agent may take to exit by itself after its input closes.
var stopGrace = 5 * time.Second

// stopProcess ends an agent whose input is already closed. Agents exit by themselves and close
// their MCP servers' input, so the servers can clean up (stop test devices, release locks);
// Covey leaves those to finish. Only an agent that does not exit gets SIGTERM, then its whole
// process group SIGTERM and SIGKILL.
func stopProcess(cmd *exec.Cmd, closed <-chan struct{}) {
	wait := func(d time.Duration) bool {
		select {
		case <-closed:
			return true
		case <-time.After(d):
			return false
		}
	}
	if wait(stopGrace) {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if wait(3 * time.Second) {
		return
	}
	_ = killGroup(cmd, false)
	if !wait(3 * time.Second) {
		_ = killGroup(cmd, true)
	}
}
