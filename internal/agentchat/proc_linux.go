//go:build linux

// Agent processes run in their own process group so Covey can stop the whole tree.

package agentchat

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// Agents run in their own process group so Covey can stop the whole tree (node spawns children).
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killGroup(cmd *exec.Cmd, hard bool) error {
	if cmd.Process == nil {
		return nil
	}
	sig := syscall.SIGTERM
	if hard {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
		return cmd.Process.Signal(sig)
	}
	return nil
}

func statUID(st os.FileInfo) int {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(s.Uid)
	}
	return -1
}

// pidAlive reports whether a detached-job process owned by this user is still running (not a zombie).
func pidAlive(pid int) bool {
	if pid <= 1 || pid == os.Getpid() {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
			if st := s[i+2]; st == 'Z' || st == 'X' || st == 'x' {
				return false
			}
		}
	}
	return true
}
