// Tests the chat's CPU choice: accepted values, what it is applied to and when, its place in the chat's info and in chats made from it, and the end of an agent a crashed Covey left behind.
package agentchat

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"covey/internal/chatprocs"
	"covey/internal/cpushare"
)

func TestChatCPUChoice(t *testing.T) {
	if !chatprocs.Supported() {
		t.Skip("no /proc")
	}
	type call struct {
		pids  []int
		least bool
	}
	var calls []call
	old := applyShare
	applyShare = func(_ string, pids []int, least bool) error { calls = append(calls, call{pids, least}); return nil }
	t.Cleanup(func() { applyShare = old })

	m := NewManager(t.TempDir(), &Launcher{})
	id := "cpu" + newID()
	s := newSession(m, Info{ID: id, Provider: "claude", Status: StatusIdle})
	s.dir = t.TempDir()
	m.registerChat(s)
	if s.Info().CPU != cpushare.Default {
		t.Fatalf("a chat starts with %q", s.Info().CPU)
	}
	start := func() int {
		cmd := exec.Command("sh", "-c", "sleep 60; :")
		cmd.Env = append(os.Environ(), chatprocs.EnvVar+"="+id)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // detached
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
		return cmd.Process.Pid
	}
	job := start()
	time.Sleep(100 * time.Millisecond)

	m.refreshProcessCounts(chatprocs.Scan())
	if len(calls) != 0 {
		t.Fatal("a chat on the normal share was touched")
	}
	str := func(v string) *string { return &v }
	if _, err := m.Configure(id, ConfigRequest{CPU: str("half")}); err == nil {
		t.Fatal("an unknown choice was accepted")
	}
	info, err := m.Configure(id, ConfigRequest{CPU: str(cpushare.Least)})
	if err != nil || info.CPU != cpushare.Least || len(calls) != 1 || !calls[0].least || !slices.Contains(calls[0].pids, job) {
		t.Fatalf("least: %v %q %+v", err, info.CPU, calls)
	}
	later := start()
	time.Sleep(100 * time.Millisecond)
	m.refreshProcessCounts(chatprocs.Scan())
	if len(calls) != 2 || !slices.Contains(calls[1].pids, later) {
		t.Fatalf("a job started later was missed: %+v", calls)
	}
	info, err = m.Configure(id, ConfigRequest{CPU: str(cpushare.Default)})
	if err != nil || info.CPU != cpushare.Default || len(calls) != 3 || calls[2].least || len(calls[2].pids) < 2 {
		t.Fatalf("back to default: %v %q %+v", err, info.CPU, calls)
	}
}

func TestCrashedCoveysAgentEnds(t *testing.T) {
	if !chatprocs.Supported() {
		t.Skip("no /proc")
	}
	m := NewManager(t.TempDir(), &Launcher{})
	id := "left" + newID()
	s := newSession(m, Info{ID: id, Provider: "claude", Status: StatusIdle, CPU: cpushare.Least})
	s.dir = t.TempDir()
	m.registerChat(s)
	start := func() *exec.Cmd {
		cmd := exec.Command("sh", "-c", "sleep 60; :")
		cmd.Env = append(os.Environ(), chatprocs.EnvVar+"="+id)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
		return cmd
	}
	agent, job := start(), start()
	time.Sleep(100 * time.Millisecond)
	s.setProcRoot(agent)
	s.noteAgentProcess(cpushare.Least)
	b, err := os.ReadFile(s.agentProcessFile())
	var a agentProcess
	if err != nil || json.Unmarshal(b, &a) != nil || a.PID != agent.Process.Pid || a.Start == 0 {
		t.Fatalf("not noted: %v %s", err, b)
	}
	ended := make(chan struct{})
	go func() { _ = agent.Wait(); close(ended) }()
	m.endLeftAgents()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the left agent still runs")
	}
	if syscall.Kill(job.Process.Pid, 0) != nil {
		t.Fatal("the chat's detached job ended too")
	}
	if _, err := os.Stat(s.agentProcessFile()); err == nil {
		t.Fatal("the note stayed")
	}
}
