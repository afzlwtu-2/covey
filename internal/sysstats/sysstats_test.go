// Tests for the CPU, RAM and GPU readout: /proc parsing, delta math, GPU sources, the Android tiers, the shared sample and the JSON shape.
package sysstats

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const statA = `cpu  100 0 100 700 100 0 0 0 50 0
cpu0 50 0 50 350 50 0 0 0 25 0
intr 1 2 3
`

const statB = `cpu  160 0 140 720 120 0 0 0 80 0
cpu0 80 0 70 360 60 0 0 0 40 0
`

const meminfo = `MemTotal:       16000000 kB
MemFree:         2000000 kB
MemAvailable:    4000000 kB
Buffers:          100000 kB
`

func TestParseCPULine(t *testing.T) {
	a, ok := parseProcStat(statA)
	// total is user..steal (guest excluded: it is already inside user), idle is idle+iowait.
	if !ok || a.total != 1000 || a.idle != 800 {
		t.Fatalf("a = %+v %v", a, ok)
	}
	b, _ := parseProcStat(statB)
	if b.total != 1140 || b.idle != 840 {
		t.Fatalf("b = %+v", b)
	}
	// 140 ticks passed, 40 idle: 100/140 busy.
	if pct, ok := busyPercent(a, b); !ok || pct != 71 {
		t.Fatalf("busy = %d %v", pct, ok)
	}
	if _, ok := busyPercent(b, a); ok {
		t.Fatal("a counter going back gave a figure")
	}
	for _, bad := range []string{"", "cpu0 1 2 3 4 5", "cpu 1 2 x 4 5", "cpu 1 2"} {
		if _, ok := parseCPULine(bad); ok {
			t.Fatalf("%q parsed", bad)
		}
	}
}

func TestMeterNeedsFreshPreviousReading(t *testing.T) {
	var m meter
	t0 := time.Unix(1000, 0)
	a, _ := parseProcStat(statA)
	b, _ := parseProcStat(statB)
	if _, ok := m.next(a, t0); ok {
		t.Fatal("first reading gave a figure")
	}
	if pct, ok := m.next(b, t0.Add(2*time.Second)); !ok || pct != 71 {
		t.Fatalf("second = %d %v", pct, ok)
	}
	if _, ok := m.next(ticks{idle: 900, total: 1300}, t0.Add(40*time.Second)); ok {
		t.Fatal("a reading older than 30 s gave a figure")
	}
}

func TestRAMFromMeminfo(t *testing.T) {
	var s Stats
	s.setRAM(meminfo)
	if !s.RAMAvailable || s.RAMPercent != 75 || s.RAMTotalGB != 15.26 || s.RAMUsedGB != 11.44 {
		t.Fatalf("%+v", s)
	}
	var none Stats
	none.setRAM("MemTotal: 100 kB\n") // no MemAvailable: not guessed
	if none.RAMAvailable {
		t.Fatal("RAM without MemAvailable")
	}
}

func TestParseNeed(t *testing.T) {
	if ParseNeed("") != All || ParseNeed("bogus") != All {
		t.Fatal("empty need is not everything")
	}
	if n := ParseNeed("cpu, GPU"); n != (Need{CPU: true, GPU: true}) {
		t.Fatalf("%+v", n)
	}
}

// fakeFS serves files from a map; missing names are permission errors, as on Android.
type fakeFS struct {
	mu    sync.Mutex
	files map[string][]string // successive contents; the last repeats
	reads map[string]int
}

func (f *fakeFS) readFile(p string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.files[p]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrPermission}
	}
	if f.reads == nil {
		f.reads = map[string]int{}
	}
	i := min(f.reads[p], len(v)-1)
	f.reads[p]++
	return []byte(v[i]), nil
}

func (f *fakeFS) glob(pattern string) ([]string, error) {
	var out []string
	for p := range f.files {
		if ok, _ := filepath.Match(pattern, p); ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

func noSleep(context.Context, time.Duration) error { return nil }

func TestLinuxSourceTakesTwoReadingsOnlyWhenNeeded(t *testing.T) {
	f := &fakeFS{files: map[string][]string{
		"/proc/stat":    {statA, statB, statB},
		"/proc/meminfo": {meminfo},
		"/sys/class/drm/card0/device/gpu_busy_percent": {"37\n"},
	}}
	var slept int
	l := &linuxSource{readFile: f.readFile, glob: f.glob, now: time.Now,
		sleep: func(context.Context, time.Duration) error { slept++; return nil }}
	s := l.sample(context.Background(), All)
	want := Stats{CPUAvailable: true, CPUPercent: 71, CPUSource: "/proc/stat",
		RAMAvailable: true, RAMPercent: 75, RAMUsedGB: 11.44, RAMTotalGB: 15.26,
		GPUAvailable: true, GPUPercent: 37, GPUSource: "/sys/class/drm/card0/device/gpu_busy_percent"}
	if s != want || slept != 1 {
		t.Fatalf("got %+v slept %d", s, slept)
	}
	// The next sample measures against the previous one: one read, no wait.
	f.files["/proc/stat"] = []string{"cpu  190 0 170 740 140 0 0 0 0 0\n"}
	f.reads["/proc/stat"] = 0
	s = l.sample(context.Background(), Need{CPU: true})
	if slept != 1 || f.reads["/proc/stat"] != 1 || s.CPUPercent != 60 || s.RAMAvailable || s.GPUAvailable {
		t.Fatalf("second sample %+v slept %d", s, slept)
	}
}

func TestLinuxWithoutBusyCounterHasNoGPU(t *testing.T) {
	f := &fakeFS{files: map[string][]string{"/proc/stat": {statA, statB}}}
	l := &linuxSource{readFile: f.readFile, glob: f.glob, now: time.Now, sleep: noSleep}
	if s := l.sample(context.Background(), Need{GPU: true}); s.GPUAvailable || s.GPUSource != "" {
		t.Fatalf("%+v", s)
	}
}

func TestAndroidGPUFigures(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		max   int64
		want  int
		ok    bool
	}{
		{"ged scaled by clock", []string{"G:80 0 20", "R:[REALOPP] FmeterFreq: 700000, Vgpu: 1", "P:Power State: Active: 1"}, 1400000, 40, true},
		{"ged powered down", []string{"G:100 0 0", "P:PowerCount: 0"}, 1400000, 0, true},
		{"ged no clock limit", []string{"G:55 1 44"}, 0, 55, true},
		{"kgsl", []string{"K:23 %"}, 0, 23, true},
		{"devfreq", []string{"F1:300000000", "F2:900000000"}, 0, 33, true},
		{"nothing read", nil, 0, 0, false},
	}
	for _, c := range cases {
		if got, ok := parseGPULines(c.lines, c.max); got != c.want || ok != c.ok {
			t.Errorf("%s: %d %v", c.name, got, ok)
		}
	}
	g := parseGPUInit([]string{"2000", "@@CPU:ok", "@@GPU:ged:" + gedUtil + ":" + gedStatus, "@@MAXOPP:[00] freq: 1400000, volt: 80000"})
	if g.kind != "ged" || g.primary != gedUtil || g.secondary != gedStatus || g.maxKhz != 1400000 {
		t.Fatalf("%+v", g)
	}
	if script := gpuSampleScript(gpuSrc{kind: "kgsl", primary: kgslPaths[0]}); !strings.Contains(script, "'"+kgslPaths[0]+"'") {
		t.Fatalf("script %q", script)
	}
}

func TestAndroidDirectGPU(t *testing.T) {
	f := &fakeFS{files: map[string][]string{
		"/sys/class/devfreq/13000000.mali/cur_freq": {"450000000\n"},
		"/sys/class/devfreq/13000000.mali/max_freq": {"900000000\n"},
	}}
	g := detectGPUDirect(f.readFile, f.glob)
	if g.kind != "freq" {
		t.Fatalf("%+v", g)
	}
	if pct, ok := parseGPULines(gpuDirectLines(g, f.readFile), g.maxKhz); !ok || pct != 50 {
		t.Fatalf("%d %v", pct, ok)
	}
}

func newTestAndroid(f *fakeFS) *androidSource {
	return &androidSource{readFile: f.readFile, glob: f.glob, now: time.Now, sleep: noSleep}
}

// Standard tier: /proc/stat and the GPU are denied, root is off and the app refuses the
// shell-user socket. RAM only; no figure is made up and su is never run.
func TestAndroidStandardTierReportsRAMOnly(t *testing.T) {
	f := &fakeFS{files: map[string][]string{"/proc/meminfo": {meminfo}}}
	a := newTestAndroid(f)
	a.rootOptIn = func() bool { return false }
	var rootTries, shellTries int
	a.openRoot = func(context.Context) (*shell, error) { rootTries++; return nil, errors.New("no") }
	a.openShellUser = func(context.Context) (*shell, error) {
		shellTries++
		return nil, errors.New("start Shizuku and allow Covey, turn on Root access, or turn on Local ADB")
	}
	s := a.sample(context.Background(), All)
	want := Stats{RAMAvailable: true, RAMPercent: 75, RAMUsedGB: 11.44, RAMTotalGB: 15.26}
	if s != want {
		t.Fatalf("%+v", s)
	}
	if rootTries != 0 || shellTries != 1 {
		t.Fatalf("root %d shell-user %d", rootTries, shellTries)
	}
	// A refusal is not asked again on every sample.
	a.sample(context.Background(), All)
	if shellTries != 1 {
		t.Fatalf("shell-user asked %d times", shellTries)
	}
}

func TestRootPrefGatesSu(t *testing.T) {
	on := `<map><boolean name="shizuku_enabled" value="true" /><boolean name="root_enabled" value="true" /></map>`
	off := `<map><boolean name="root_enabled" value="false" /></map>`
	if !rootEnabledPref([]byte(on)) || rootEnabledPref([]byte(off)) || rootEnabledPref(nil) {
		t.Fatal("root_enabled misread")
	}
}

// startTestShell runs this machine's sh as a stand-in for the privileged shell.
func startTestShell(t *testing.T, mode string) *shell {
	t.Helper()
	cmd := exec.Command("sh")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip("no sh:", err)
	}
	s := newShell(mode, stdin, stdout, func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.init(ctx, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s
}

func TestAndroidShizukuShellReadsCPU(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc/stat")
	}
	f := &fakeFS{files: map[string][]string{"/proc/meminfo": {meminfo}}}
	a := newTestAndroid(f)
	a.sleep = sleepCtx
	a.rootOptIn = func() bool { return false }
	a.openShellUser = func(context.Context) (*shell, error) { return startTestShell(t, "shizuku"), nil }
	s := a.sample(context.Background(), Need{CPU: true, GPU: true})
	if !s.CPUAvailable || s.CPUSource != "shizuku" || !s.Shizuku || s.Rooted || s.CPUPercent < 0 || s.CPUPercent > 100 {
		t.Fatalf("%+v", s)
	}
	a.mu.Lock()
	a.drop(a.sh)
	a.mu.Unlock()
}

// fakeShellUser speaks the app's shell-user frames on a Unix socket and runs sh, or refuses.
func fakeShellUser(t *testing.T, mode, refusal string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ss")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "shell-user.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if k, _, err := readFrame(c); err != nil || k != frameRequest {
			return
		}
		if refusal != "" {
			_ = writeFrame(c, frameFail, []byte(refusal))
			_ = writeFrame(c, frameExit, []byte{0, 0, 0, 1})
			return
		}
		cmd := exec.Command("sh")
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		if cmd.Start() != nil {
			return
		}
		if mode != "" {
			_ = writeFrame(c, frameMode, []byte(mode))
		}
		go func() {
			for {
				k, p, err := readFrame(c)
				if err != nil {
					_ = stdin.Close()
					return
				}
				if k == frameStdin {
					_, _ = stdin.Write(p)
				}
			}
		}()
		buf := make([]byte, 4096)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				_ = writeFrame(c, frameStdout, buf[:n])
			}
			if err != nil {
				break
			}
		}
		_ = cmd.Wait()
		_ = writeFrame(c, frameExit, []byte{0, 0, 0, 0})
	}()
	return path
}

func TestShellUserSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s, err := startShellUser(ctx, fakeShellUser(t, "shizuku", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if s.mode != "shizuku" {
		t.Fatalf("mode %q", s.mode)
	}
	lines, err := s.run(ctx, "echo hello")
	if err != nil || len(lines) != 1 || lines[0] != "hello" {
		t.Fatalf("%q %v", lines, err)
	}
	// An app without the mode frame: the access is not named.
	old, err := startShellUser(ctx, fakeShellUser(t, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer old.close()
	if old.mode != "shell" {
		t.Fatalf("mode %q", old.mode)
	}
	if _, err := startShellUser(ctx, fakeShellUser(t, "", "Shizuku access is off in Covey's Settings")); err == nil ||
		!strings.Contains(err.Error(), "Shizuku access is off") {
		t.Fatalf("refusal: %v", err)
	}
}

func TestShellRunIsBounded(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	s := newShell("root", io.Discard, pr, func() { pr.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := s.run(ctx, "true"); err == nil || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
	if !s.stopped() {
		t.Fatal("a shell that timed out stays open")
	}
}

type countingSource struct {
	calls atomic.Int32
	delay time.Duration
}

func (c *countingSource) sample(ctx context.Context, need Need) Stats {
	c.calls.Add(1)
	time.Sleep(c.delay)
	return Stats{RAMAvailable: need.RAM, CPUAvailable: need.CPU, CPUPercent: 12}
}

func TestConcurrentViewersShareOneSample(t *testing.T) {
	src := &countingSource{delay: 100 * time.Millisecond}
	s := newSampler(src)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := s.Get(context.Background(), All); !got.CPUAvailable || got.CPUPercent != 12 {
				t.Errorf("%+v", got)
			}
		}()
	}
	wg.Wait()
	if n := src.calls.Load(); n != 1 {
		t.Fatalf("%d samples for 20 viewers", n)
	}
	// Within half a second the same sample answers, also for a narrower need.
	s.Get(context.Background(), Need{RAM: true})
	if n := src.calls.Load(); n != 1 {
		t.Fatalf("cached sample not reused: %d", n)
	}
}

func TestNarrowSampleDoesNotAnswerWiderNeed(t *testing.T) {
	src := &countingSource{}
	s := newSampler(src)
	s.Get(context.Background(), Need{RAM: true})
	if got := s.Get(context.Background(), All); !got.CPUAvailable {
		t.Fatalf("CPU missing: %+v", got)
	}
	if n := src.calls.Load(); n != 2 {
		t.Fatalf("%d samples", n)
	}
}

func TestHandlerJSONShape(t *testing.T) {
	s := newSampler(&countingSource{})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/chat/system?need=cpu,ram,gpu", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"cpu_available": "bool", "cpu_percent": "num", "cpu_source": "string",
		"ram_available": "bool", "ram_percent": "num", "ram_used_gb": "num", "ram_total_gb": "num",
		"gpu_available": "bool", "gpu_percent": "num", "gpu_source": "string",
		"rooted": "bool", "shizuku": "bool",
	}
	if len(m) != len(want) {
		t.Fatalf("keys %v", m)
	}
	for k, kind := range want {
		ok := false
		switch m[k].(type) {
		case bool:
			ok = kind == "bool"
		case float64:
			ok = kind == "num"
		case string:
			ok = kind == "string"
		}
		if !ok {
			t.Errorf("%s = %#v, want %s", k, m[k], kind)
		}
	}
}

// TestLiveReadout prints this machine's readout (go test -run Live -v).
func TestLiveReadout(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc only")
	}
	w := httptest.NewRecorder()
	New(t.TempDir()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/chat/system", nil))
	var s Stats
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if !s.CPUAvailable || !s.RAMAvailable || s.RAMTotalGB <= 0 {
		t.Fatalf("%s", w.Body.String())
	}
	t.Logf("%s", strings.TrimSpace(w.Body.String()))
}
