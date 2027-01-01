//go:build linux

// Tests the CPU share with real processes: into the chat's group and back, a systemd-run job, work that outlives its starter, who wins on a full CPU, and the idle policy without a user manager.
package cpushare

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func child(t *testing.T, script string) int {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func needManager(t *testing.T) place {
	t.Helper()
	p, ok := findPlace()
	if !ok {
		t.Skip("no systemd user manager runs this test")
	}
	return p
}

func TestChatMovesToSpareCPUAndBack(t *testing.T) {
	p := needManager(t)
	chat := "test" + strconv.Itoa(os.Getpid())
	own := p.base + "/" + slice + "/" + chatScope(chat)
	a := child(t, "sleep 60 & sleep 60; :")
	b := child(t, "sleep 60; :")
	gone := child(t, "exit 0")
	time.Sleep(100 * time.Millisecond)
	if err := Apply(chat, []int{gone, a, b}, true); err != nil {
		t.Fatal(err)
	}
	if cgroupOf(a) != own || cgroupOf(b) != own || !idle(p.base+"/"+slice) {
		t.Fatalf("not on spare CPU: %s, %s, idle %v", cgroupOf(a), cgroupOf(b), idle(p.base+"/"+slice))
	}
	// A process that joins later goes to the same group.
	c := child(t, "sleep 60; :")
	if err := Apply(chat, []int{a, b, c}, true); err != nil || cgroupOf(c) != own {
		t.Fatalf("joining: %v, %s", err, cgroupOf(c))
	}
	if err := Apply(chat, []int{a, b, c}, false); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{a, b, c} {
		if cgroupOf(pid) != p.self {
			t.Fatalf("not back: %s, want %s", cgroupOf(pid), p.self)
		}
	}
}

func TestDetachedUnitGetsSpareCPU(t *testing.T) {
	needManager(t)
	unit := "covey-cpushare-test-" + strconv.Itoa(os.Getpid()) + ".service"
	if out, err := exec.Command("systemd-run", "--user", "--collect", "--quiet", "--unit="+unit, "sleep", "60").CombinedOutput(); err != nil {
		t.Skipf("systemd-run: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("systemctl", "--user", "stop", unit).Run() })
	out, _ := exec.Command("systemctl", "--user", "show", unit, "-p", "MainPID", "--value").Output()
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid == 0 {
		t.Fatalf("no process: %s", out)
	}
	cg := cgroupOf(pid)
	for _, least := range []bool{true, false} {
		if err := Apply("unit", []int{pid}, least); err != nil {
			t.Fatal(err)
		}
		if cgroupOf(pid) != cg || idle(cg) != least {
			t.Fatalf("least %v: in %s, idle %v", least, cgroupOf(pid), idle(cg))
		}
	}
}

// On one full CPU, normal work gets nearly all of it and the chat the whole CPU once it is free.
func TestNormalWorkWins(t *testing.T) {
	needManager(t)
	ticks := func(pid int) int {
		b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		f := bytes.Fields(b[bytes.LastIndexByte(b, ')')+1:])
		n, _ := strconv.Atoi(string(f[11]))
		return n
	}
	var set unix.CPUSet
	set.Set(0)
	pin := func(pid int) {
		if err := unix.SchedSetaffinity(pid, &set); err != nil {
			t.Fatal(err)
		}
	}
	chat := child(t, "while :; do :; done")
	pin(chat)
	if err := Apply("wins"+strconv.Itoa(os.Getpid()), []int{chat}, true); err != nil {
		t.Fatal(err)
	}
	normal := child(t, "while :; do :; done")
	pin(normal)
	c, n := ticks(chat), ticks(normal)
	time.Sleep(time.Second)
	c, n = ticks(chat)-c, ticks(normal)-n
	t.Logf("on the same CPU for 1 s: chat %d ticks, normal work %d", c, n)
	if n < 10 || c*5 > n {
		t.Fatalf("chat %d ticks, normal work %d", c, n)
	}
}

func TestIdlePolicyWithoutManager(t *testing.T) {
	pid := child(t, "sleep 60; :")
	if err := setPolicy([]int{pid}, true); err != nil {
		t.Fatal(err)
	}
	policy := func() int {
		r, _, _ := unix.Syscall(unix.SYS_SCHED_GETSCHEDULER, uintptr(pid), 0, 0)
		return int(r)
	}
	if policy() != unix.SCHED_IDLE {
		t.Fatalf("policy %d", policy())
	}
	if err := setPolicy([]int{pid}, false); err != nil { // refused without privileges is fine
		t.Fatal(err)
	}
}

func TestChatScopeName(t *testing.T) {
	if got := chatScope("../a-B1"); got != "covey-chat-aB1.scope" || filepath.Base(got) != got {
		t.Fatal(got)
	}
	if Apply("../", nil, true) == nil {
		t.Fatal("a chat without an ID was accepted")
	}
}
