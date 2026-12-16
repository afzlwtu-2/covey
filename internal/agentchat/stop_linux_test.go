// Tests that stopping an agent leaves its MCP servers time to clean up and still ends an agent that hangs.
package agentchat

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func startGroup(t *testing.T, script string) (*exec.Cmd, chan struct{}, int) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, _ := out.Read(buf)
	child, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { _ = cmd.Wait(); close(closed) }()
	return cmd, closed, child
}

func TestStopLeavesAnExitedAgentsChildrenToFinish(t *testing.T) {
	// The agent starts a "server" child and exits by itself.
	cmd, closed, child := startGroup(t, "sleep 30 & echo $!; sleep 0.2; exit 0")
	defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }()
	start := time.Now()
	stopProcess(cmd, closed)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("stop took %s", time.Since(start))
	}
	if err := syscall.Kill(child, 0); err != nil {
		t.Fatalf("the agent's child was killed: %v", err)
	}
}

func TestStopEndsAnAgentThatHangs(t *testing.T) {
	old := stopGrace
	stopGrace = 200 * time.Millisecond
	t.Cleanup(func() { stopGrace = old })
	cmd, closed, child := startGroup(t, "trap '' TERM; sleep 30 & echo $!; wait")
	start := time.Now()
	stopProcess(cmd, closed)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("agent still running")
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("stop took %s", time.Since(start))
	}
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(child, 0); err == nil {
		t.Fatal("a hung agent's group survived")
	}
}
