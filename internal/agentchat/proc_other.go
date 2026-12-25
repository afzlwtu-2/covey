//go:build !linux

// Process control where process groups are not used: signal the agent itself.

package agentchat

import (
	"os"
	"os/exec"
)

func setProcAttr(cmd *exec.Cmd) {}

func killGroup(cmd *exec.Cmd, hard bool) error {
	if cmd.Process == nil {
		return nil
	}
	if hard {
		return cmd.Process.Kill()
	}
	return cmd.Process.Signal(os.Interrupt)
}

func statUID(st os.FileInfo) int { return os.Getuid() }

func pidAlive(int) bool { return false }
