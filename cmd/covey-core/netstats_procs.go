// Lists the programs in Covey's terminal (descendants of its tmux server) that have network connections open.
package main

import (
	"bufio"
	"bytes"
	"context"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type terminalConn struct {
	Proto string `json:"proto"`
	Peer  string `json:"peer"`
	Rx    *int64 `json:"bytes_received,omitempty"`
	Tx    *int64 `json:"bytes_sent,omitempty"`
}

type terminalProcess struct {
	PID         int            `json:"pid"`
	Name        string         `json:"name"`
	Group       string         `json:"group"`
	Connections []terminalConn `json:"connections"`
}

var (
	ssOwner = regexp.MustCompile(`\("([^"]*)",pid=(\d+),`)
	ssRx    = regexp.MustCompile(`\bbytes_received:(\d+)`)
	ssTx    = regexp.MustCompile(`\bbytes_sent:(\d+)`)
)

// terminalProcesses reads the sockets with ss (the user's own processes need no root on
// Linux) and keeps those of programs started in Covey's terminal.
func terminalProcesses(ctx context.Context) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ss", "-H", "-tunaipe").Output()
	if err != nil {
		return map[string]any{"processes": []terminalProcess{}, "socket_access": false, "error": "ss is not available"}
	}
	terminal := coveyTerminalPIDs()
	byPID := map[int]*terminalProcess{}
	var owners []*terminalProcess
	var conn *terminalConn
	flush := func() {
		if conn != nil {
			for _, p := range owners {
				if len(p.Connections) < 64 {
					p.Connections = append(p.Connections, *conn)
				}
			}
		}
		conn, owners = nil, nil
	}
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		text := strings.TrimSpace(lines.Text())
		if strings.HasPrefix(text, "tcp ") || strings.HasPrefix(text, "udp ") {
			flush()
			fields := strings.Fields(text)
			if len(fields) < 6 || strings.HasSuffix(fields[5], ":*") || loopbackPeer(fields[5]) {
				continue
			}
			for _, m := range ssOwner.FindAllStringSubmatch(text, -1) {
				pid, _ := strconv.Atoi(m[2])
				if !terminal[pid] {
					continue
				}
				p := byPID[pid]
				if p == nil {
					p = &terminalProcess{PID: pid, Name: m[1], Group: "termux", Connections: []terminalConn{}}
					byPID[pid] = p
				}
				owners = append(owners, p)
			}
			if len(owners) > 0 {
				conn = &terminalConn{Proto: fields[0], Peer: fields[5]}
			}
		}
		if conn != nil {
			if m := ssRx.FindStringSubmatch(text); m != nil {
				v, _ := strconv.ParseInt(m[1], 10, 64)
				conn.Rx = &v
			}
			if m := ssTx.FindStringSubmatch(text); m != nil {
				v, _ := strconv.ParseInt(m[1], 10, 64)
				conn.Tx = &v
			}
		}
	}
	flush()
	procs := make([]terminalProcess, 0, len(byPID))
	for _, p := range byPID {
		procs = append(procs, *p)
	}
	return map[string]any{"processes": procs, "socket_access": true}
}

func loopbackPeer(peer string) bool {
	if ap, err := netip.ParseAddrPort(strings.Trim(peer, "[]")); err == nil {
		return ap.Addr().Unmap().IsLoopback()
	}
	host := peer
	if i := strings.LastIndexByte(peer, ':'); i > 0 {
		host = peer[:i]
	}
	host = strings.Trim(host, "[]")
	if i := strings.IndexByte(host, '%'); i > 0 {
		host = host[:i]
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Unmap().IsLoopback()
}

// tmuxTerminalPIDs is every process under Covey's tmux server (tmux -L covey), including
// daemons a pane started, which stay in the pane's systemd scope after they detach.
func coveyTerminalPIDs() map[int]bool { return tmuxTerminalPIDs(terminalTmuxSocket) }

// terminalTmuxSocket is the tmux server Covey's terminal runs on; tests use another.
var terminalTmuxSocket = "covey"

func tmuxTerminalPIDs(socket string) map[int]bool {
	parent := map[int]int{}
	cgroup := map[int]string{}
	var servers []int
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(stat)
		leader := false
		if i := strings.LastIndexByte(s, ')'); i > 0 {
			if f := strings.Fields(s[i+1:]); len(f) > 3 {
				parent[pid], _ = strconv.Atoi(f[1])
				sid, _ := strconv.Atoi(f[3])
				leader = sid == pid
			}
		}
		if cg, err := os.ReadFile(filepath.Join("/proc", d.Name(), "cgroup")); err == nil {
			cgroup[pid] = strings.TrimSpace(string(cg))
		}
		if cmd, err := os.ReadFile(filepath.Join("/proc", d.Name(), "cmdline")); err == nil {
			args := strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")
			// The server leads its own session (setsid); a client such as list-panes does not.
			if len(args) > 2 && filepath.Base(args[0]) == "tmux" && leader {
				for i := 1; i+1 < len(args); i++ {
					if args[i] == "-L" && args[i+1] == socket {
						servers = append(servers, pid)
					}
				}
			}
		}
	}
	isServer := map[int]bool{}
	// The scope the server runs in belongs to whatever started it; a pane's program sits in
	// it for a moment before tmux moves it to its own scope.
	serverScope := map[string]bool{}
	for _, s := range servers {
		isServer[s] = true
		serverScope[cgroup[s]] = true
	}
	out := map[int]bool{}
	scopes := map[string]bool{}
	for pid := range parent {
		for p, n := parent[pid], 0; p > 1 && n < 64; p, n = parent[p], n+1 {
			if isServer[p] {
				out[pid] = true
				if cg := cgroup[pid]; strings.Contains(cg, "tmux-spawn") && !serverScope[cg] {
					scopes[cg] = true
				}
				break
			}
		}
	}
	for pid, cg := range cgroup {
		if scopes[cg] && !isServer[pid] {
			out[pid] = true
		}
	}
	return out
}
