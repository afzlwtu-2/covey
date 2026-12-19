// Tests that a chat's processes group into the agent, its MCP helpers and the owner-visible jobs (shells, browsers pulled out of a helper, detached daemons, zombies), and that Stop ends a job's whole tree but never the agent or another chat's process.
package chatprocs

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestGroupSplitsAgentHelpersAndJobs(t *testing.T) {
	const marker = "/s/c1/attachments"
	procs := []Proc{
		{PID: 10, PPID: 1, Args: []string{"python3", "/bin/ch", "run", "--", "-p", "--add-dir", marker}},
		{PID: 11, PPID: 10, Args: []string{"claude", "-p", "--add-dir", marker}, RSS: 100},
		{PID: 12, PPID: 11, Args: []string{"node", "/n/bin/firebase", "mcp"}, RSS: 5},
		{PID: 13, PPID: 11, Args: []string{"covey-core", "--state", "/s", "mcp"}},
		// The browser Covey's MCP server started: its own job, not part of the helper.
		{PID: 14, PPID: 13, Args: []string{"/usr/bin/chromium", "--user-data-dir=/s/browser/profile", "--headless=new"}, RSS: 300},
		{PID: 15, PPID: 14, Args: []string{"/usr/lib/chromium/chromium", "--type=renderer"}, RSS: 700},
		// A background shell and what it runs.
		{PID: 20, PPID: 11, Args: []string{"/usr/bin/zsh", "-c", "source /h/.claude/shell-snapshots/s.sh 2>/dev/null || true && eval 'npm run dev' < /dev/null"}, RSS: 1},
		{PID: 21, PPID: 20, Args: []string{"node", "vite"}, RSS: 50},
		// A shell that ended and was not collected.
		{PID: 22, PPID: 11, State: 'Z', Comm: "zsh"},
		// A server that daemonized away from the agent's tree.
		{PID: 30, PPID: 1, Args: []string{"/usr/bin/python3", "-m", "http.server"}, RSS: 9},
		{PID: 31, PPID: 30, Args: []string{"sleep", "100"}},
	}
	for i := range procs {
		if procs[i].State == 0 {
			procs[i].State = 'S'
		}
	}
	cpu := map[int]float64{14: 10, 15: 90, 21: 5}
	u := Group(procs, 10, marker, cpu)
	if u.Agent == nil || u.Agent.PID != 11 || u.Agent.Name != "claude" || u.Agent.Procs != 2 {
		t.Fatalf("agent: %+v", u.Agent)
	}
	if len(u.Helpers) != 2 || u.Helpers[0].Name != "firebase" || u.Helpers[1].Name != "covey-core" || u.Helpers[1].Procs != 1 {
		t.Fatalf("helpers: %+v", u.Helpers)
	}
	jobs := map[int]Job{}
	for _, j := range u.Jobs {
		jobs[j.PID] = j
	}
	if len(jobs) != 4 {
		t.Fatalf("jobs: %+v", u.Jobs)
	}
	if b := jobs[14]; b.Kind != KindBrowser || !b.Headless || b.Procs != 2 || b.CPU != 100 || b.RSS != 1000 {
		t.Fatalf("browser: %+v", b)
	}
	if s := jobs[20]; s.Kind != KindShell || s.Name != "zsh" || s.Procs != 2 || s.CPU != 5 || s.Detached {
		t.Fatalf("shell: %+v", s)
	}
	if z := jobs[22]; z.Kind != KindZombie {
		t.Fatalf("zombie: %+v", z)
	}
	if d := jobs[30]; d.Kind != KindProcess || !d.Detached || d.Procs != 2 || d.Name != "http.server" {
		t.Fatalf("detached: %+v", d)
	}
	// With the agent gone, its children are all detached jobs, helpers included.
	if u := Group(procs[2:], 0, "", nil); u.Agent != nil || len(u.Helpers) != 0 || len(u.Jobs) == 0 {
		t.Fatalf("no agent: %+v", u)
	}
}

// startTree starts sh (job) → sleep under chat's ID and returns the sh process.
func startTree(t *testing.T, chat string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sh", "-c", "sleep 60 & sleep 60; :")
	cmd.Env = append(os.Environ(), EnvVar+"="+chat)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	deadline := time.Now().Add(3 * time.Second)
	for len(Scan()[chat]) < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(Scan()[chat]); n < 3 {
		t.Fatalf("test tree has %d processes", n)
	}
	return cmd
}

func TestStopEndsTheJobTreeOnly(t *testing.T) {
	if !Supported() {
		t.Skip("no /proc")
	}
	chat := "test-" + strconv.Itoa(os.Getpid())
	other := chat + "-other"
	job := startTree(t, chat)
	foreign := startTree(t, other)
	// Another chat's process is not this chat's to stop.
	if _, err := Stop(chat, foreign.Process.Pid, 1, 0, "", time.Second); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stopped another chat's process: %v", err)
	}
	var start uint64
	for _, p := range Scan()[chat] {
		if p.PID == job.Process.Pid {
			start = p.Start
		}
	}
	if _, err := Stop(chat, job.Process.Pid, start+1, 0, "", time.Second); !errors.Is(err, ErrNotFound) {
		t.Fatalf("accepted stale process identity: %v", err)
	}
	n, err := Stop(chat, job.Process.Pid, start, 0, "", 2*time.Second)
	if err != nil || n != 3 {
		t.Fatalf("stop: %d %v", n, err)
	}
	for _, p := range Scan()[chat] {
		if p.State != 'Z' {
			t.Fatalf("process %d %v still runs", p.PID, p.Args)
		}
	}
	if len(Scan()[other]) < 3 {
		t.Fatal("the other chat's processes were touched")
	}
}

func TestStopRefusesTheAgent(t *testing.T) {
	if !Supported() {
		t.Skip("no /proc")
	}
	chat := "test-agent-" + strconv.Itoa(os.Getpid())
	root := startTree(t, chat)
	if _, err := Stop(chat, root.Process.Pid, 1, root.Process.Pid, "", time.Second); !errors.Is(err, ErrAgent) {
		t.Fatalf("stopped the agent: %v", err)
	}
}

func TestCPUSampler(t *testing.T) {
	var s Sampler
	now := time.Now()
	s.CPU(map[string][]Proc{"c": {{PID: 1, Start: 5, Ticks: 100}}}, now)
	got := s.CPU(map[string][]Proc{"c": {{PID: 1, Start: 5, Ticks: 150}, {PID: 2, Start: 9, Ticks: 7}}}, now.Add(time.Second))
	if got[1] != 50 || got[2] != 0 {
		t.Fatalf("cpu: %v", got)
	}
}
