// Tells whether a program in Covey's Android terminal may be using the network, so Home does not count protocol overhead as Terminal traffic.
package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"covey/internal/netstats"
)

func init() {
	if runtime.GOOS == "android" {
		netstats.TerminalBusy = terminalNetworkBusy
	}
}

// markTerminalBusy checks every 30 s, so a download that starts and ends between two reads
// of the counters (Home refreshes, the 15-minute history) still counts as the terminal's.
// When the terminal turns busy or idle it also settles the bytes so far with the app's UID
// counts (ask), so the app's own downloads before a terminal program starts stay out of it.
func markTerminalBusy(ctx context.Context, state string, ask func() *[2]int64) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	was := false
	for first := true; ; first = false {
		busy := terminalNetworkBusy()
		if busy != was && !first {
			if uid := ask(); uid != nil {
				netstats.CloseTerminalInterval(state, *uid, was)
			}
		}
		was = busy
		if busy {
			netstats.MarkTerminalBusy(state)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// quietPrograms never use the network themselves: shells, tmux and the prompt helpers.
var quietPrograms = map[string]bool{"sh": true, "bash": true, "fish": true, "zsh": true, "dash": true,
	"mksh": true, "login": true, "tmux": true, "starship": true, "zoxide": true, "sleep": true,
	"cat": true, "less": true, "nano": true, "vim": true, "nvim": true, "top": true, "htop": true}

// termuxProgram reports whether exe is a Termux package's program (not Covey's own binaries,
// which live in the app's library directory and count their bytes themselves).
func termuxProgram(exe string) bool { return strings.Contains(exe, "/com.termux/files/usr/") }

// terminalNetworkBusy scans this app's processes (Android lets an app see only its own) for a
// Termux program that may use the network: anything but a shell, tmux or an editor, and not
// ssh/scp/rsync carried by Covey's own proxy, whose bytes Covey already counts as SSH.
func terminalNetworkBusy() bool { return terminalNetworkBusyIn("/proc") }

func terminalNetworkBusyIn(proc string) bool {
	dirs, err := os.ReadDir(proc)
	if err != nil {
		return true // cannot tell: keep counting the UID's other bytes as the terminal's
	}
	exe := map[int]string{}
	parent := map[int]int{}
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		path, err := os.Readlink(filepath.Join(proc, d.Name(), "exe"))
		if err != nil {
			continue
		}
		exe[pid] = path
		if stat, err := os.ReadFile(filepath.Join(proc, d.Name(), "stat")); err == nil {
			s := string(stat)
			if i := strings.LastIndexByte(s, ')'); i > 0 {
				if f := strings.Fields(s[i+1:]); len(f) > 1 {
					parent[pid], _ = strconv.Atoi(f[1])
				}
			}
		}
	}
	coveyProxied := map[int]bool{}
	for pid, path := range exe {
		if termuxProgram(path) || !strings.Contains(filepath.Base(path), "covey") {
			continue
		}
		// e.g. ssh -o ProxyCommand='covey … agent-ssh-proxy', perhaps through `sh -c`.
		for p := parent[pid]; p > 1; p = parent[p] {
			coveyProxied[p] = true
			if !quietPrograms[filepath.Base(exe[p])] {
				break
			}
		}
	}
	for pid, path := range exe {
		if !termuxProgram(path) || quietPrograms[filepath.Base(path)] || coveyProxied[pid] {
			continue
		}
		return true
	}
	return false
}
