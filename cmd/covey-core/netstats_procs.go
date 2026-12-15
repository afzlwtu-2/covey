// Lists the programs in Covey's terminal, managed scopes, agent chats, and Covey app with open or gateway-routed network connections.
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

	netprocess "covey/internal/netgw/process"
)

type terminalConn struct {
	Proto   string `json:"proto"`
	Peer    string `json:"peer"`
	Rx      *int64 `json:"bytes_received,omitempty"`
	Tx      *int64 `json:"bytes_sent,omitempty"`
	Source  string `json:"source,omitempty"`
	Blocked bool   `json:"blocked,omitempty"`
}

type terminalProcess struct {
	PID         int            `json:"pid"`
	Name        string         `json:"name"`
	Group       string         `json:"group"`
	Connections []terminalConn `json:"connections"`
}

var (
	ssOwner   = regexp.MustCompile(`\("([^"]*)",pid=(\d+),`)
	ssRx      = regexp.MustCompile(`\bbytes_received:(\d+)`)
	ssTx      = regexp.MustCompile(`\bbytes_sent:(\d+)`)
	ssTxAcked = regexp.MustCompile(`\bbytes_acked:(\d+)`)
)

// terminalProcesses reads sockets via ss and merges live/recent Covey VPN and process-proxy
// flows so programs in Covey's terminal, managed scopes, agent chats, and Covey app are visible.
func terminalProcesses(ctx context.Context, state string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	byPID := map[int]*terminalProcess{}
	socketAccess := false
	var errMsg string

	out, err := exec.CommandContext(ctx, "ss", "-H", "-tunaipe").Output()
	if err != nil {
		errMsg = "ss is not available"
	} else {
		socketAccess = true
		managed := coveyManagedPIDs()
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
					group, ok := managed[pid]
					if !ok {
						continue
					}
					p := byPID[pid]
					if p == nil {
						p = &terminalProcess{PID: pid, Name: m[1], Group: group, Connections: []terminalConn{}}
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
				} else if conn.Tx == nil {
					if m := ssTxAcked.FindStringSubmatch(text); m != nil {
						v, _ := strconv.ParseInt(m[1], 10, 64)
						conn.Tx = &v
					}
				}
			}
		}
		flush()
	}

	// Merge live and recent (30 s) flows routed through Covey's VPN gateway or process proxy.
	if state != "" {
		flows := append(
			netprocess.ReadGatewayFlows(netprocess.VPNStatusPath(state), 30*time.Second),
			netprocess.ReadGatewayFlows(netprocess.ProxyFlowsPath(state), 30*time.Second)...,
		)
		if len(flows) > 0 {
			socketAccess = true
		}
		for _, f := range flows {
			pid := f.PID
			name := strings.TrimSpace(f.Process)
			group := "termux"
			if pid <= 0 {
				if f.Source == "vpn" {
					pid = -1
					name = "Covey VPN gateway"
				} else {
					pid = -2
					name = "Covey process proxy"
				}
			} else if name == "" {
				name = strconv.Itoa(pid)
			}
			if strings.HasPrefix(name, "covey") || strings.HasPrefix(name, "libcovey_") {
				group = "app"
			}
			p := byPID[pid]
			if p == nil {
				p = &terminalProcess{PID: pid, Name: name, Group: group, Connections: []terminalConn{}}
				byPID[pid] = p
			}
			if len(p.Connections) < 64 {
				rx, tx := f.Rx, f.Tx
				p.Connections = append(p.Connections, terminalConn{
					Proto:   f.Proto,
					Peer:    f.Peer,
					Rx:      &rx,
					Tx:      &tx,
					Source:  f.Source,
					Blocked: f.Blocked,
				})
			}
		}
	}

	procs := make([]terminalProcess, 0, len(byPID))
	for _, p := range byPID {
		procs = append(procs, *p)
	}
	res := map[string]any{"processes": procs, "socket_access": socketAccess}
	if !socketAccess && errMsg != "" {
		res["error"] = errMsg
	}
	return res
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

// coveyTerminalPIDs is every process under Covey's tmux server (tmux -L covey), including
// daemons a pane started, which stay in the pane's systemd scope after they detach.
func coveyTerminalPIDs() map[int]bool { return tmuxTerminalPIDs(terminalTmuxSocket) }

// coveyManagedPIDs returns PID -> group ("termux" for terminal/agent/scoped programs, "app"
// for Covey's own core/sidecar processes).
func coveyManagedPIDs() map[int]string {
	out := map[int]string{}
	for pid := range coveyTerminalPIDs() {
		out[pid] = "termux"
	}
	parent := map[int]int{}
	cgroup := map[int]string{}
	comm := map[int]string{}
	var coveyCorePIDs []int
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 0 {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(stat)
		if open := strings.IndexByte(s, '('); open >= 0 {
			if close := strings.LastIndexByte(s, ')'); close > open {
				name := s[open+1 : close]
				comm[pid] = name
				if f := strings.Fields(s[close+1:]); len(f) > 1 {
					parent[pid], _ = strconv.Atoi(f[1])
				}
				if name == "covey-core" || name == "covey" || strings.HasPrefix(name, "covey-") || strings.HasPrefix(name, "libcovey_") {
					out[pid] = "app"
					if name == "covey-core" || strings.HasPrefix(name, "libcovey_core") {
						coveyCorePIDs = append(coveyCorePIDs, pid)
					}
				}
			}
		}
		if cg, err := os.ReadFile(filepath.Join("/proc", d.Name(), "cgroup")); err == nil {
			cgs := strings.TrimSpace(string(cg))
			cgroup[pid] = cgs
			if strings.Contains(cgs, "covey-net-") {
				if _, exists := out[pid]; !exists {
					out[pid] = "termux"
				}
			}
		}
	}
	isCore := map[int]bool{}
	for _, p := range coveyCorePIDs {
		isCore[p] = true
	}
	for pid := range parent {
		if _, exists := out[pid]; exists {
			continue
		}
		for p, n := parent[pid], 0; p > 1 && n < 64; p, n = parent[p], n+1 {
			if isCore[p] {
				name := comm[pid]
				if strings.HasPrefix(name, "covey") || strings.HasPrefix(name, "libcovey_") {
					out[pid] = "app"
				} else {
					out[pid] = "termux"
				}
				break
			}
		}
	}
	return out
}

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
