// Keeps Covey's headless Linux browsers from starving the device: they run in a systemd scope with a low CPU weight and a CPU cap (a page renders WebGL on the CPU through SwiftShader), and the agent stops them once no agent has used one for IdleAfter.
package browserhost

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// IdleAfter is how long Covey's headless browsers may stay unused before the agent stops them.
// A page left open (a Flutter or WebGL preview) keeps rendering, on the CPU without a GPU; the
// next browser action starts the browser again (sign-ins stay in its profile).
const IdleAfter = 20 * time.Minute

// cpuWeight is the headless browser's cgroup CPU weight (systemd's default is 100), so agents'
// builds and tests come first when the CPU is busy.
const cpuWeight = 20

// cpuQuota caps a headless browser at a quarter of the CPUs (at least one).
func cpuQuota() int { return max(100, runtime.NumCPU()*25) }

func usedPath(state string) string { return filepath.Join(state, "browser-used") }

// MarkUsed records that an agent used one of Covey's browsers now.
func MarkUsed(state string) {
	if runtime.GOOS == "android" {
		return
	}
	p := usedPath(state)
	now := time.Now()
	if os.Chtimes(p, now, now) != nil {
		_ = os.WriteFile(p, nil, 0o600)
	}
}

// scoped runs a headless browser in its own systemd user scope with a low CPU weight and a CPU
// cap. Its renderer and GPU processes stay there (the main process may move to its own app
// scope; it does little work). Without a systemd user manager the command is unchanged.
func scoped(dir, bin string, args []string, env []string) (string, []string) {
	sr, err := exec.LookPath("systemd-run")
	if err != nil || envOf(env, "XDG_RUNTIME_DIR") == "" {
		return bin, args
	}
	unit := "covey-browser-" + filepath.Base(dir) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	pre := []string{"--user", "--scope", "--collect", "--quiet", "--unit=" + unit,
		"-p", "CPUWeight=" + strconv.Itoa(cpuWeight), "-p", "CPUQuota=" + strconv.Itoa(cpuQuota()) + "%", "--", bin}
	return sr, append(pre, args...)
}

// ownBrowser is the PID in dir's pid file when that process is still Covey's headless browser
// for dir (its command line names dir's profile), so a reused PID is never signalled.
func ownBrowser(dir string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		return 0, false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 {
		return 0, false
	}
	cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return 0, false
	}
	args := strings.Split(string(cmd), "\x00")
	headless, mine := false, false
	for _, a := range args {
		headless = headless || strings.HasPrefix(a, "--headless")
		mine = mine || a == "--user-data-dir="+filepath.Join(dir, "profile")
	}
	return pid, headless && mine
}

// StopIdle stops Covey's headless browsers on Linux when no agent has used one for idle and
// returns the folders it stopped. Visible windows stay: the owner may be looking at them.
func StopIdle(state string, idle time.Duration, now time.Time) []string {
	if runtime.GOOS == "android" {
		return nil
	}
	var stopped []string
	for _, dir := range browserDirs(state) {
		if _, ok := ownBrowser(dir); !ok {
			continue
		}
		if !idleFor(state, dir, idle, now) {
			continue
		}
		if dir == firefoxDir(state) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, _ = SyncFirefox(ctx, state) // refreshed sign-ins go back to Firefox first
			cancel()
		}
		mu.Lock() // EndpointWith marks a use under the same lock: check again
		if _, ok := ownBrowser(dir); ok && idleFor(state, dir, idle, now) {
			stopDir(dir)
			stopped = append(stopped, dir)
		}
		mu.Unlock()
	}
	return stopped
}

// idleFor says no agent used the browser in dir for idle: the last use is the newer of the
// stamp and the browser's start (its pid file).
func idleFor(state, dir string, idle time.Duration, now time.Time) bool {
	var last time.Time
	for _, p := range []string{usedPath(state), filepath.Join(dir, "pid")} {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(last) {
			last = st.ModTime()
		}
	}
	return now.Sub(last) >= idle
}

// StopWhenIdle checks once a minute until ctx ends and stops browsers idle for IdleAfter.
func StopWhenIdle(ctx context.Context, state string) {
	if runtime.GOOS == "android" {
		return
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			for _, dir := range StopIdle(state, IdleAfter, now) {
				fmt.Fprintf(os.Stderr, "{\"browser_idle_stopped\":%q}\n", dir)
			}
		}
	}
}
