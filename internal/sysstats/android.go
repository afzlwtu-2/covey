// Android readout: RAM for every tier; CPU and GPU directly where the kernel allows, else through live root or the app's Shizuku/Local ADB shell.
package sysstats

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const (
	// shellMaxAge restarts the privileged shell, so root or Shizuku taken away shows
	// within this long (the app re-checks root as often).
	shellMaxAge = 30 * time.Second
	// shellIdle closes the shell once nobody has looked for this long.
	shellIdle = 15 * time.Second
	// shellRetry waits this long after a refused or failed start.
	shellRetry = 30 * time.Second
	// directRecheck is how often a denied direct read is tried again (each denial is an
	// SELinux audit line, so not on every sample).
	directRecheck = 5 * time.Minute
)

// androidSource runs as the app's uid, where /proc/stat and most GPU counters are
// usually denied. Standard tier: RAM only. Root (opted in under Settings and live) or the
// shell-user socket (Shizuku, Local ADB) adds CPU and GPU, as the app's own stats do.
type androidSource struct {
	readFile func(string) ([]byte, error)
	glob     func(string) ([]string, error)
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	// rootOptIn reports whether the owner turned Root access on in the app (no su
	// prompt is ever raised otherwise).
	rootOptIn func() bool
	// openRoot and openShellUser start a privileged shell, or fail.
	openRoot      func(ctx context.Context) (*shell, error)
	openShellUser func(ctx context.Context) (*shell, error)

	mu      sync.Mutex
	cpu     meter
	cpuMode string // which path the meter's previous reading came from
	direct  directProbe
	sh      *shell
	idle    *time.Timer
	retryAt time.Time
}

type directProbe struct {
	at     time.Time
	statOK bool
	gpu    gpuSrc
}

func newAndroidSource(state string) *androidSource {
	prefs := filepath.Join(filepath.Dir(filepath.Dir(state)), "shared_prefs", "covey-settings.xml")
	socket := filepath.Join(state, "shell-user.sock")
	a := &androidSource{readFile: os.ReadFile, glob: filepath.Glob, now: time.Now, sleep: sleepCtx}
	a.rootOptIn = func() bool {
		b, err := os.ReadFile(prefs)
		return err == nil && rootEnabledPref(b)
	}
	a.openRoot = func(ctx context.Context) (*shell, error) {
		su, err := findSu()
		if err != nil {
			return nil, err
		}
		return startRoot(ctx, su)
	}
	a.openShellUser = func(ctx context.Context) (*shell, error) {
		if _, err := os.Stat(socket); err != nil {
			return nil, err
		}
		return startShellUser(ctx, socket)
	}
	return a
}

var rootPrefRE = regexp.MustCompile(`<boolean\s+name="root_enabled"\s+value="true"\s*/>`)

// rootEnabledPref reads the app's Root access switch from its settings file (the app
// turns it off itself when root goes away).
func rootEnabledPref(xml []byte) bool { return rootPrefRE.Match(xml) }

func findSu() (string, error) {
	if p, err := exec.LookPath("su"); err == nil {
		return p, nil
	}
	for _, p := range []string{"/system/bin/su", "/system/xbin/su", "/sbin/su", "/debug_ramdisk/su"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("no su")
}

func (a *androidSource) sample(ctx context.Context, need Need) Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out Stats
	if need.RAM {
		if b, err := a.readFile("/proc/meminfo"); err == nil {
			out.setRAM(string(b))
		}
	}
	if !need.CPU && !need.GPU {
		return out
	}
	now := a.now()
	if a.direct.at.IsZero() || now.Sub(a.direct.at) > directRecheck {
		_, err := a.readFile("/proc/stat")
		a.direct = directProbe{at: now, statOK: err == nil, gpu: detectGPUDirect(a.readFile, a.glob)}
	}
	var sh *shell
	if (need.CPU && !a.direct.statOK) || (need.GPU && a.direct.gpu.kind == "") {
		sh = a.shell(ctx)
	}
	if need.GPU {
		switch {
		case a.direct.gpu.kind != "":
			if pct, ok := parseGPULines(gpuDirectLines(a.direct.gpu, a.readFile), a.direct.gpu.maxKhz); ok {
				out.GPUAvailable, out.GPUPercent, out.GPUSource = true, pct, a.direct.gpu.primary
			}
		case sh != nil && sh.gpu.kind != "":
			if lines, err := sh.run(ctx, gpuSampleScript(sh.gpu)); err == nil {
				if pct, ok := parseGPULines(lines, sh.gpu.maxKhz); ok {
					out.GPUAvailable, out.GPUPercent, out.GPUSource = true, pct, sh.mode
				}
			} else {
				a.drop(sh)
				sh = nil
			}
		}
	}
	if need.CPU {
		var p *probe
		switch {
		case a.direct.statOK:
			p = &probe{read: a.readStat, set: func(pct int) {
				out.CPUAvailable, out.CPUPercent, out.CPUSource = true, pct, "/proc/stat"
			}}
			a.useMeter("/proc/stat")
		case sh != nil && sh.cpuOK:
			mode := sh.mode
			p = &probe{read: func(ctx context.Context) (ticks, error) { return shellStat(ctx, sh) }, set: func(pct int) {
				out.CPUAvailable, out.CPUPercent, out.CPUSource = true, pct, mode
			}}
			a.useMeter(mode)
		}
		if p != nil {
			p.m = &a.cpu
			measure(ctx, a.now, a.sleep, []probe{*p})
		}
	}
	if sh != nil && sh.stopped() {
		a.drop(sh)
		sh = nil
	}
	// The tier that read the figures, checked live: a shell that started and answered.
	if sh != nil {
		out.Rooted = sh.mode == "root"
		out.Shizuku = sh.mode == "shizuku"
	}
	return out
}

// useMeter starts the CPU meter over when its readings come from another path.
func (a *androidSource) useMeter(mode string) {
	if a.cpuMode != mode {
		a.cpu.reset()
		a.cpuMode = mode
	}
}

func (a *androidSource) readStat(context.Context) (ticks, error) {
	b, err := a.readFile("/proc/stat")
	if err != nil {
		return ticks{}, err
	}
	if t, ok := parseProcStat(string(b)); ok {
		return t, nil
	}
	return ticks{}, errNoCounter
}

func shellStat(ctx context.Context, sh *shell) (ticks, error) {
	lines, err := sh.run(ctx, `IFS= read -r c < /proc/stat 2>/dev/null && printf 'C:%s\n' "$c"`)
	if err != nil {
		return ticks{}, err
	}
	for _, l := range lines {
		if len(l) > 2 && l[:2] == "C:" {
			if t, ok := parseCPULine(l[2:]); ok {
				return t, nil
			}
		}
	}
	return ticks{}, errNoCounter
}

// shell returns the running privileged shell or starts one: live root first when the
// owner turned it on (as the app's own stats do), else the shell-user socket.
func (a *androidSource) shell(ctx context.Context) *shell {
	now := a.now()
	if a.sh != nil && (a.sh.stopped() || now.Sub(a.sh.started) > shellMaxAge) {
		a.drop(a.sh)
	}
	if a.sh == nil && now.After(a.retryAt) {
		var sh *shell
		var err error
		if a.rootOptIn() {
			sh, err = a.openRoot(ctx)
		}
		if sh == nil && ctx.Err() == nil {
			sh, err = a.openShellUser(ctx)
		}
		if sh == nil || err != nil {
			a.retryAt = now.Add(shellRetry)
			return nil
		}
		sh.started = now
		a.sh = sh
	}
	if a.sh != nil {
		a.armIdle()
	}
	return a.sh
}

// armIdle closes the shell once nobody has asked for shellIdle.
func (a *androidSource) armIdle() {
	if a.idle != nil {
		a.idle.Stop()
	}
	sh := a.sh
	a.idle = time.AfterFunc(shellIdle, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.sh == sh {
			a.drop(sh)
		}
	})
}

func (a *androidSource) drop(sh *shell) {
	sh.close()
	if a.sh == sh {
		a.sh = nil
	}
}
