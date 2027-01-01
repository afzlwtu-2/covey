// Package chatprocs finds the processes an agent chat started (every one inherits COVEY_CHAT_ID, even after it leaves the agent's process tree), groups them into jobs (shells, browsers, servers, zombies) with their CPU and memory use, and stops a job on the owner's request.
package chatprocs

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// EnvVar is the variable Covey sets for every agent chat process (agentchat's launcher).
const EnvVar = "COVEY_CHAT_ID"

// Proc is one process of a chat.
type Proc struct {
	PID, PPID, PGID int
	State           byte // R, S, D, Z, T…
	Comm            string
	Args            []string
	Ticks           uint64 // user+system CPU clock ticks
	Start           uint64 // start time in clock ticks after boot
	RSS             int64  // bytes
}

// Job kinds.
const (
	KindShell   = "shell"   // a shell or command the agent ran
	KindBrowser = "browser" // a Chromium-family browser and its helper processes
	KindProcess = "process" // anything else (a dev server, a build)
	KindZombie  = "zombie"  // ended, waiting for its parent to collect it
	KindHelper  = "helper"  // the agent's MCP servers: part of the agent
)

// Job is one thing a chat runs: a process and everything it started.
type Job struct {
	PID      int     `json:"pid"`
	Kind     string  `json:"kind"`
	Name     string  `json:"name"`
	Start    uint64  `json:"start_ticks"`        // identity together with PID
	Started  int64   `json:"started"`            // Unix ms
	CPU      float64 `json:"cpu"`                // percent of one core, summed over its processes
	RSS      int64   `json:"rss"`                // bytes
	Procs    int     `json:"procs"`              // processes in the job
	Zombies  int     `json:"zombies,omitempty"`  // of them, ended and not collected
	Headless bool    `json:"headless,omitempty"` // browser without a window
	Detached bool    `json:"detached,omitempty"` // left the agent's tree (daemonized, or the agent ended)
	State    string  `json:"state,omitempty"`    // the job process's state letter
}

// Usage is a chat's process report.
type Usage struct {
	Jobs []Job `json:"jobs"`
	// Agent is the agent itself (its CLI and wrappers) and Helpers its MCP servers.
	Agent   *Job  `json:"agent,omitempty"`
	Helpers []Job `json:"helpers,omitempty"`
	At      int64 `json:"at"` // Unix ms
}

// Count is the number of processes in the visible jobs.
func (u Usage) Count() int {
	n := 0
	for _, job := range u.Jobs {
		n += job.Procs
	}
	return n
}

// Supported says whether this platform has /proc to read.
func Supported() bool { return runtime.GOOS == "linux" || runtime.GOOS == "android" }

var procRoot = "/proc"

// Scan lists this user's processes that carry EnvVar, by chat ID.
func Scan() map[string][]Proc {
	out := map[string][]Proc{}
	if !Supported() {
		return out
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return out
	}
	uid := os.Getuid()
	needle := []byte(EnvVar + "=")
	owners := map[int]string{}
	var zombies []Proc
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		dir := filepath.Join(procRoot, e.Name())
		if st, err := os.Stat(dir); err != nil || int(st.Sys().(*syscall.Stat_t).Uid) != uid {
			continue
		}
		env, err := os.ReadFile(filepath.Join(dir, "environ"))
		if err != nil || len(env) == 0 {
			// A zombie no longer has an environment. Attribute it to its living parent.
			if p, ok := readProc(dir, pid); ok && p.State == 'Z' {
				zombies = append(zombies, p)
			}
			continue
		}
		chat := ""
		for _, kv := range bytes.Split(env, []byte{0}) {
			if v, ok := bytes.CutPrefix(kv, needle); ok {
				chat = string(v)
				break
			}
		}
		if chat == "" {
			continue
		}
		p, ok := readProc(dir, pid)
		if ok {
			out[chat] = append(out[chat], p)
			owners[pid] = chat
		}
	}
	for _, p := range zombies {
		if chat := owners[p.PPID]; chat != "" {
			out[chat] = append(out[chat], p)
		}
	}
	return out
}

// StartTime identifies a process together with its PID; 0 when it is gone.
func StartTime(pid int) uint64 {
	p, _ := readProc(filepath.Join(procRoot, strconv.Itoa(pid)), pid)
	return p.Start
}

func readProc(dir string, pid int) (Proc, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return Proc{}, false
	}
	// comm is in parentheses and may hold spaces or parentheses: split at the last ')'.
	s := string(b)
	l, r := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if l < 0 || r < l {
		return Proc{}, false
	}
	f := strings.Fields(s[r+1:])
	if len(f) < 22 {
		return Proc{}, false
	}
	num := func(i int) uint64 { n, _ := strconv.ParseUint(f[i], 10, 64); return n }
	p := Proc{PID: pid, Comm: s[l+1 : r], State: f[0][0], PPID: int(num(1)), PGID: int(num(2)),
		Ticks: num(11) + num(12), Start: num(19), RSS: int64(num(21)) * int64(os.Getpagesize())}
	if cmd, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
		for _, a := range strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00") {
			if a != "" {
				p.Args = append(p.Args, a)
			}
		}
	}
	return p, true
}

// clkTck is the kernel's clock ticks per second (USER_HZ: 100 on Linux and Android).
const clkTck = 100

// Sampler turns two scans into CPU percentages.
type Sampler struct {
	mu   sync.Mutex
	prev map[[2]uint64]uint64 // (pid, start) -> ticks
	at   time.Time
}

// CPU sets each process's CPU percent since the previous sample (0 for new processes) and
// remembers this sample. It returns the percent by PID.
func (s *Sampler) CPU(procs map[string][]Proc, now time.Time) map[int]float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int]float64{}
	next := map[[2]uint64]uint64{}
	secs := now.Sub(s.at).Seconds()
	for _, list := range procs {
		for _, p := range list {
			k := [2]uint64{uint64(p.PID), p.Start}
			next[k] = p.Ticks
			if before, ok := s.prev[k]; ok && secs > 0 && p.Ticks >= before {
				out[p.PID] = float64(p.Ticks-before) / clkTck / secs * 100
			}
		}
	}
	s.prev, s.at = next, now
	return out
}

// Age is how long ago the previous sample was taken.
func (s *Sampler) Age(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.at.IsZero() {
		return time.Duration(1<<63 - 1)
	}
	return now.Sub(s.at)
}

// bootTime is when the system started, to turn start ticks into wall time.
var bootTime = sync.OnceValue(func() time.Time {
	b, err := os.ReadFile(filepath.Join(procRoot, "stat"))
	if err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "btime "); ok {
				if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
					return time.Unix(n, 0)
				}
			}
		}
	}
	return time.Time{}
})

// Group turns a chat's processes into jobs. root is the agent process Covey started (0 when
// the agent is not running) and marker an argument of its command line that its wrappers
// (ch run, sh -c exec) pass on to the agent CLI, so they are recognized as the agent.
func Group(procs []Proc, root int, marker string, cpu map[int]float64) Usage {
	byPID := map[int]Proc{}
	kids := map[int][]int{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	for _, p := range procs {
		if _, ok := byPID[p.PPID]; ok && p.PPID != p.PID {
			kids[p.PPID] = append(kids[p.PPID], p.PID)
		}
	}
	for _, k := range kids {
		sort.Ints(k)
	}
	// The agent: root and the chain of descendants that carry the marker.
	agent := map[int]bool{}
	if _, ok := byPID[root]; ok {
		agent[root] = true
		queue := []int{root}
		for len(queue) > 0 {
			pid := queue[0]
			queue = queue[1:]
			for _, c := range kids[pid] {
				if marker != "" && hasArg(byPID[c].Args, marker) {
					agent[c] = true
					queue = append(queue, c)
				}
			}
		}
	}
	claimed := map[int]bool{}
	for pid := range agent {
		claimed[pid] = true
	}
	var u Usage
	// subtree collects a job's processes, leaving browsers below it to their own job.
	var subtree func(pid int, into *[]int)
	subtree = func(pid int, into *[]int) {
		claimed[pid] = true
		*into = append(*into, pid)
		for _, c := range kids[pid] {
			if !claimed[c] && !isBrowserMain(byPID[c]) {
				subtree(c, into)
			}
		}
	}
	makeJob := func(pid int, kind string, detached bool) Job {
		var members []int
		subtree(pid, &members)
		p := byPID[pid]
		j := Job{PID: pid, Kind: kind, Name: name(p), Start: p.Start, Detached: detached,
			State: string(p.State), Procs: len(members)}
		j.Started = startedMs(p)
		for _, m := range members {
			j.CPU += cpu[m]
			j.RSS += byPID[m].RSS
			if byPID[m].State == 'Z' {
				j.Zombies++
			}
		}
		if kind == KindBrowser {
			base := filepath.Base(p.Args[0])
			j.Headless = hasArgPrefix(p.Args, "--headless") || base == "headless_shell" || base == "chrome-headless-shell"
		}
		return j
	}
	// Browsers first, wherever they are (an MCP server starts them, and they outlive it).
	for _, p := range procs {
		if !agent[p.PID] && isBrowserMain(p) && !isBrowserMain(byPID[p.PPID]) {
			_, inTree := byPID[p.PPID]
			u.Jobs = append(u.Jobs, makeJob(p.PID, KindBrowser, !inTree))
		}
	}
	// The agent's own children: MCP servers are helpers, the rest are jobs.
	agentPIDs := make([]int, 0, len(agent))
	for pid := range agent {
		agentPIDs = append(agentPIDs, pid)
	}
	sort.Ints(agentPIDs)
	for _, a := range agentPIDs {
		for _, c := range kids[a] {
			if claimed[c] {
				continue
			}
			p := byPID[c]
			switch {
			case p.State == 'Z':
				u.Jobs = append(u.Jobs, makeJob(c, KindZombie, false))
			case isHelper(p):
				u.Helpers = append(u.Helpers, makeJob(c, KindHelper, false))
			case isShell(p):
				u.Jobs = append(u.Jobs, makeJob(c, KindShell, false))
			default:
				u.Jobs = append(u.Jobs, makeJob(c, KindProcess, false))
			}
		}
	}
	// Whatever is left lost its place in the tree: daemonized, or its agent ended.
	sorted := append([]Proc(nil), procs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PID < sorted[j].PID })
	for _, p := range sorted {
		if claimed[p.PID] {
			continue
		}
		if _, ok := byPID[p.PPID]; ok && !agent[p.PPID] {
			continue // collected with its parent below
		}
		kind := KindProcess
		switch {
		case p.State == 'Z':
			kind = KindZombie
		case isShell(p):
			kind = KindShell
		}
		u.Jobs = append(u.Jobs, makeJob(p.PID, kind, true))
	}
	// The agent CLI is the deepest marker carrier; its usage includes the wrappers'.
	if len(agent) > 0 {
		deepest := root
		for _, pid := range agentPIDs {
			if depth(byPID, pid, root) > depth(byPID, deepest, root) {
				deepest = pid
			}
		}
		p := byPID[deepest]
		a := Job{PID: deepest, Kind: "agent", Name: name(p), Start: p.Start,
			Procs: len(agentPIDs), State: string(p.State), Started: startedMs(p)}
		for _, m := range agentPIDs {
			a.CPU += cpu[m]
			a.RSS += byPID[m].RSS
		}
		u.Agent = &a
	}
	sort.SliceStable(u.Jobs, func(i, j int) bool { return u.Jobs[i].Started < u.Jobs[j].Started })
	if u.Jobs == nil {
		u.Jobs = []Job{}
	}
	return u
}

// startedMs is when p started (Unix ms; 0 when unknown).
func startedMs(p Proc) int64 {
	if bt := bootTime(); !bt.IsZero() {
		return bt.Add(time.Duration(p.Start) * time.Second / clkTck).UnixMilli()
	}
	return 0
}

func depth(by map[int]Proc, pid, root int) int {
	d := 0
	for pid != root && d < 64 {
		p, ok := by[pid]
		if !ok {
			return d
		}
		pid = p.PPID
		d++
	}
	return d
}

func hasArg(args []string, a string) bool {
	for _, x := range args {
		if x == a {
			return true
		}
	}
	return false
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, x := range args {
		if strings.HasPrefix(x, prefix) {
			return true
		}
	}
	return false
}

var browserNames = map[string]bool{"chromium": true, "chrome": true, "chromium-browser": true, "google-chrome": true,
	"headless_shell": true, "chrome-headless-shell": true, "msedge": true, "brave": true, "vivaldi-bin": true, "opera": true, "thorium": true}

// isBrowserMain says p is a Chromium-family browser's main process (its helpers carry --type=).
func isBrowserMain(p Proc) bool {
	if len(p.Args) == 0 || hasArgPrefix(p.Args, "--type=") {
		return false
	}
	base := filepath.Base(p.Args[0])
	return browserNames[base] || browserNames[p.Comm] || strings.HasSuffix(base, "chrome") && hasArgPrefix(p.Args, "--user-data-dir=")
}

func isHelper(p Proc) bool {
	if isShell(p) {
		return false
	}
	for _, arg := range p.Args {
		base := strings.ToLower(filepath.Base(arg))
		if base == "mcp" || strings.HasPrefix(base, "mcp-") || strings.HasSuffix(base, "-mcp") ||
			strings.HasSuffix(base, "_mcp.py") || strings.HasSuffix(base, "-mcp.py") {
			return true
		}
	}
	return false
}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ash": true, "mksh": true}

func isShell(p Proc) bool {
	return len(p.Args) > 0 && shells[filepath.Base(p.Args[0])] || shells[p.Comm]
}

// name identifies the program without exposing its command line.
func name(p Proc) string {
	if len(p.Args) > 0 {
		base := filepath.Base(p.Args[0])
		if interpreters[base] || strings.HasPrefix(base, "python") {
			// node /…/firebase mcp → firebase; uv run --script /…/wm-mcp.py → wm-mcp.py
			for _, a := range p.Args[1:] {
				if a != "" && !strings.HasPrefix(a, "-") && !subcommands[a] {
					return clip(filepath.Base(a), 60)
				}
			}
		}
		return base
	}
	return p.Comm
}

var interpreters = map[string]bool{"node": true, "nodejs": true, "bun": true, "deno": true, "uv": true, "uvx": true,
	"npx": true, "npm": true, "pnpm": true, "yarn": true, "dart": true, "java": true, "ruby": true, "perl": true, "php": true, "go": true}

var subcommands = map[string]bool{"run": true, "exec": true, "x": true, "dlx": true, "tool": true}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// ErrNotFound means the process is not one of the chat's jobs (it ended, or is not the chat's).
var ErrNotFound = errors.New("that process is not running for this chat any more")

// ErrAgent means the process is part of the agent: stopping the chat ends it.
var ErrAgent = errors.New("that process is part of the agent; stop the chat to end it")

// ErrZombie means the process has ended and waits for its parent to collect it.
var ErrZombie = errors.New("that process has already ended; it goes away when its parent (usually the agent) collects it or stops")

// Members lists the PIDs of a job in u's process list: the job process and what it started.
func Members(procs []Proc, pid int) []int {
	kids := map[int][]int{}
	for _, p := range procs {
		if !isBrowserMain(p) {
			kids[p.PPID] = append(kids[p.PPID], p.PID)
		}
	}
	var out []int
	var walk func(int)
	walk = func(p int) {
		out = append(out, p)
		for _, c := range kids[p] {
			walk(c)
		}
	}
	walk(pid)
	return out
}

// Stop ends a chat's job: SIGTERM to the job process and everything below it (re-read from
// /proc, excluding separately listed browsers), then SIGKILL to what is left
// after grace. It returns how many processes it signalled.
func Stop(chat string, pid int, start uint64, root int, marker string, grace time.Duration) (int, error) {
	procs := Scan()[chat]
	u := Group(procs, root, marker, nil)
	var job *Job
	for i := range u.Jobs {
		if u.Jobs[i].PID == pid {
			job = &u.Jobs[i]
		}
	}
	if job == nil {
		for _, h := range u.Helpers {
			if h.PID == pid {
				return 0, ErrAgent
			}
		}
		if u.Agent != nil && pid == u.Agent.PID || pid == root {
			return 0, ErrAgent
		}
		return 0, ErrNotFound
	}
	if job.Kind == KindZombie {
		return 0, ErrZombie
	}
	if start == 0 || job.Start != start {
		return 0, ErrNotFound
	}
	type target struct {
		proc   Proc
		handle *os.Process
	}
	members := map[int]Proc{}
	for _, p := range procs {
		members[p.PID] = p
	}
	var pending []target
	for _, pid := range Members(procs, pid) {
		p := members[pid]
		handle, err := os.FindProcess(pid)
		if err != nil {
			return 0, err
		}
		defer handle.Release()
		if sameLiveProcess(p) {
			pending = append(pending, target{p, handle})
		}
	}
	if len(pending) == 0 || pending[0].proc.PID != pid {
		return 0, ErrNotFound
	}
	for _, p := range pending {
		if err := p.handle.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return 0, err
		}
	}
	n := len(pending)
	deadline := time.Now().Add(grace)
	for len(pending) > 0 && time.Now().Before(deadline) {
		running := pending[:0]
		for _, p := range pending {
			if sameLiveProcess(p.proc) {
				running = append(running, p)
			}
		}
		pending = running
		if len(pending) > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	for _, p := range pending {
		if sameLiveProcess(p.proc) {
			if err := p.handle.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return 0, err
			}
		}
	}
	return n, nil
}

// Recheck the start time after opening the handle and before escalating the signal.
func sameLiveProcess(p Proc) bool {
	current, ok := readProc(filepath.Join(procRoot, strconv.Itoa(p.PID)), p.PID)
	return ok && current.Start == p.Start && current.State != 'Z'
}
