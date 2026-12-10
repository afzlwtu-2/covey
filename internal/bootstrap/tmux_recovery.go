package bootstrap

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const tmuxProbeTimeout = 3 * time.Second

// tmuxResponsive asks the tmux server for its sessions. A missing server
// answers immediately with an error, which counts as responsive. Only a
// server that accepts the connection and never replies times out; Android
// leaves one like that frozen after a soft reboot or a crash of the app.
func tmuxResponsive(tmuxBin string, tmuxArgs, env []string, dir string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tmuxBin, append(append([]string{}, tmuxArgs...), "list-sessions")...)
	cmd.Env, cmd.Dir = env, dir
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Run()
	return ctx.Err() == nil
}

// reloadRunningTmux makes a tmux server that is already running read a
// rewritten ~/.tmux.conf, so a configuration upgrade (a new status bar after a
// Go-only update) shows without restarting the terminal. Without a server, or
// without Termux's tmux, it does nothing; errors are ignored.
func reloadRunningTmux(prefix, home, tmpDir string) {
	tmuxBin := filepath.Join(prefix, "bin", "tmux")
	if st, err := os.Stat(tmuxBin); err != nil || st.Mode()&0o111 == 0 {
		return
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "tmux-"+strconv.Itoa(os.Getuid()), "default")); err != nil {
		return
	}
	conf := filepath.Join(home, ".tmux.conf")
	ctx, cancel := context.WithTimeout(context.Background(), tmuxProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tmuxBin, "-f", conf, "source-file", conf)
	cmd.Env = []string{"HOME=" + home, "PREFIX=" + prefix, "TMPDIR=" + tmpDir, "TMUX_TMPDIR=" + tmpDir,
		"PATH=" + filepath.Join(prefix, "bin") + ":/system/bin", "TERM=xterm-256color"}
	cmd.Dir = home
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Run()
}

// recoverUnresponsiveTmux is only for Android's app-private tmux, whose
// binary and UID belong to Covey alone. It kills this user's tmux processes when the server no
// longer answers, plus every same-user process left in a foreign (frozen)
// cgroup with them, and removes the server socket so the next client starts a
// fresh server. It reports whether a recovery happened.
func recoverUnresponsiveTmux(tmuxBin string, tmuxArgs, env []string, dir, socketDir string) bool {
	if tmuxResponsive(tmuxBin, tmuxArgs, env, dir) {
		return false
	}
	binInfo, err := os.Stat(tmuxBin)
	if err != nil {
		return false
	}
	self := os.Getpid()
	ownCgroup, _ := os.ReadFile("/proc/self/cgroup")
	uid := os.Getuid()
	staleCgroups := map[string]bool{}
	var victims []int
	forEachUserProcess(uid, func(pid int) {
		if pid == self {
			return
		}
		if info, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "exe")); err == nil && os.SameFile(info, binInfo) {
			victims = append(victims, pid)
			// Only Android's per-app process cgroups are swept; a desktop
			// session cgroup would contain unrelated user processes.
			if group, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup")); err == nil &&
				!bytes.Equal(group, ownCgroup) && bytes.Contains(group, []byte("/uid_"+strconv.Itoa(uid)+"/pid_")) {
				staleCgroups[string(group)] = true
			}
		}
	})
	if len(staleCgroups) > 0 {
		// Shells and helpers frozen with the old server never resume on their own.
		forEachUserProcess(uid, func(pid int) {
			if pid == self {
				return
			}
			if group, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup")); err == nil && staleCgroups[string(group)] {
				victims = append(victims, pid)
			}
		})
	}
	for _, pid := range victims {
		// SIGKILL also ends stopped and cgroup-frozen processes.
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if socketDir != "" {
		_ = os.Remove(filepath.Join(socketDir, "tmux-"+strconv.Itoa(uid), "default"))
	}
	return true
}

func forEachUserProcess(uid int, visit func(pid int)) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		info, err := os.Stat(filepath.Join("/proc", entry.Name()))
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid {
			visit(pid)
		}
	}
}

const tmuxRecoveredNotice = "\r\n\x1b[33mThe previous Termux workspace stopped responding (for example after a reboot) and was restarted.\x1b[0m\r\n"

func envValue(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if len(env[i]) > len(prefix) && env[i][:len(prefix)] == prefix {
			return env[i][len(prefix):]
		}
	}
	return ""
}

// legacyTmuxEnvironment lists variables from com.afzaltahir.covey builds that a
// surviving tmux server must not hand to new panes.
var legacyTmuxEnvironment = []string{"COVEY_TERMUX_ADAPT_SO", "LD_LIBRARY_PATH", "APT_CONFIG", "DPKG_ADMINDIR"}

// refreshTmuxServerEnvironment updates a running server's global environment
// after an app update, so new windows and panes get termux-exec and the
// current CLI path. It does nothing when no server is running.
func refreshTmuxServerEnvironment(tmuxBin string, tmuxArgs, env []string, dir string) {
	var updates [][]string
	for _, key := range []string{"LD_PRELOAD", "COVEY_CLI", "PATH"} {
		if value := envValue(env, key); value != "" {
			updates = append(updates, []string{"set-environment", "-g", key, value})
		}
	}
	for _, key := range legacyTmuxEnvironment {
		updates = append(updates, []string{"set-environment", "-gu", key})
	}
	for _, args := range updates {
		ctx, cancel := context.WithTimeout(context.Background(), tmuxProbeTimeout)
		cmd := exec.CommandContext(ctx, tmuxBin, append(append([]string{}, tmuxArgs...), args...)...)
		cmd.Env, cmd.Dir = env, dir
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		cancel()
		if err != nil {
			// No server (or it refused): nothing else to refresh.
			return
		}
	}
}
