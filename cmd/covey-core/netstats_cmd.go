// Covey-only traffic accounting for CLI processes and the `netstats` command the Home traffic card reads.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	netprocess "covey/internal/netgw/process"
	"covey/internal/netstats"
	"covey/internal/storage"
	"covey/internal/toolupdate"
)

// cliTrafficService names the service a CLI command's connections count under
// until a request path says otherwise.
func cliTrafficService(command string) string {
	switch command {
	case "pull", "pull-tar", "send-file", "send-folder", "file-push", "file-remove",
		"sync-worker", "sync-local", "sync-control", "guest-pull", "update-pull", "speedtest",
		"terminal-files", "preview", "list", "stat", "roots":
		return netstats.ServiceFiles
	case "agent-ssh-proxy", "agent-terminal", "agent-ssh-run", "ssh-tab", "ssh-run",
		"peer-ssh", "host-ssh", "guest-terminal":
		return netstats.ServiceSSH
	case "desktop":
		return netstats.ServiceDesktop
	}
	return netstats.ServiceCovey
}

// cliTerminalCommand is whether a command is a terminal session or runs commands on a peer.
func cliTerminalCommand(command string) bool {
	switch command {
	case "agent-ssh-proxy", "agent-terminal", "agent-ssh-run", "ssh-tab", "ssh-run", "peer-ssh", "host-ssh", "guest-terminal", "peer-maintain":
		return true
	}
	return false
}

// startTrafficFlush records this process's counters every 2 s while they change, so Home
// shows a transfer's rate as it runs; the returned func flushes once more.
func startTrafficFlush(state string) func() {
	netstats.AutoFlush(state)
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				_ = netstats.Flush(state)
			case <-stop:
				return
			}
		}
	}()
	return func() {
		close(stop)
		_ = netstats.Flush(state)
	}
}

// netstatsCommand prints Covey's own traffic since boot: `netstats [reset] [UID_RX UID_TX]`,
// where Android's app passes its UID's bytes since boot so the terminal's share can be worked
// out. reset zeroes the day and week totals first (the Home card's reset button).
func netstatsCommand(state string, args []string) error {
	const usage = "netstats [reset] [UID_RX_BYTES UID_TX_BYTES] | netstats processes"
	if len(args) == 1 && args[0] == "processes" {
		return output(terminalProcesses(context.Background(), state))
	}
	reset := len(args) > 0 && args[0] == "reset"
	if reset {
		args = args[1:]
	}
	var uid *[2]int64
	switch len(args) {
	case 0:
	case 2:
		rx, err1 := strconv.ParseInt(args[0], 10, 64)
		tx, err2 := strconv.ParseInt(args[1], 10, 64)
		if err1 != nil || err2 != nil || rx < 0 || tx < 0 {
			return errors.New(usage)
		}
		uid = &[2]int64{rx, tx}
	default:
		return errors.New(usage)
	}
	_ = netstats.Flush(state)
	read := netstats.ReadUID
	if reset {
		read = netstats.ResetTotals
	}
	snap, err := read(state, uid)
	if err != nil {
		return err
	}
	snap.Metered, snap.Network = cachedMetered(state, time.Now())
	enrichGatewaySnapshot(state, &snap, uid != nil)
	return output(snap)
}

// enrichGatewaySnapshot attaches the unified gateway summary and sets TerminalMeasured
// when Android UID/VPN counters or Linux managed process/proxy counters are active.
func enrichGatewaySnapshot(state string, snap *netstats.Snapshot, hasUID bool) {
	policy, err := netprocess.LoadProcessPolicy(state)
	if err != nil {
		policy = netprocess.ProcessPolicy{Version: 1, Linux: "off", Android: "off"}
	}
	proxyRunning := netprocess.ProcessProxyAddress(state) != ""
	blocked := netprocess.ProxyBlockedCount(state)

	var scopes int
	var vpnActive, rootActive bool
	if runtime.GOOS == "linux" {
		if policy.Linux != "off" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			scopes = len(linuxManagedScopes(ctx))
			cancel()
		}
	} else if runtime.GOOS == "android" {
		if b, err := os.ReadFile(filepath.Join(state, "network-vpn-status.json")); err == nil {
			var v struct {
				Blocked int64 `json:"blocked_connections"`
				PID     int   `json:"pid"`
			}
			if json.Unmarshal(b, &v) == nil && v.PID > 0 {
				if _, err := os.Stat(fmt.Sprintf("/proc/%d", v.PID)); err == nil {
					vpnActive = true
					blocked += v.Blocked
				}
			}
		}
		if _, err := os.Stat(filepath.Join(state, "network-root-uid")); err == nil {
			rootActive = true
		}
	}

	var peerRules int
	if _, err := os.Stat(filepath.Join(state, "state.db")); err == nil {
		if s, err := storage.Open(state); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			peerRules, _ = s.CountOutboundBlocked(ctx)
			cancel()
			_ = s.Close()
		}
	}

	mode := policy.Linux
	active := policy.Linux != "off" || proxyRunning
	if runtime.GOOS == "android" {
		mode = policy.Android
		active = vpnActive || rootActive || proxyRunning
	}
	snap.Gateway = &netstats.GatewaySummary{
		Mode:      mode,
		Active:    active,
		Proxy:     proxyRunning,
		Scopes:    scopes,
		DenyCount: len(policy.Deny),
		PeerRules: peerRules,
		Blocked:   blocked,
	}

	hasTerminalBytes := false
	for _, r := range snap.Records {
		if r.Service == netstats.ServiceTerminal && (r.Rx > 0 || r.Tx > 0) {
			hasTerminalBytes = true
			break
		}
	}
	snap.TerminalMeasured = hasUID || vpnActive || proxyRunning || hasTerminalBytes
}

// meteredNow asks the system whether the network is metered (NetworkManager over D-Bus on
// Linux, the app's STATE/metered.json on Android). Tests replace it.
var meteredNow = toolupdate.MeteredNow

// meteredFresh is how long the netstats command trusts its last answer: Home reads the
// counters every few seconds and need not ask D-Bus each time.
const meteredFresh = 20 * time.Second

// cachedMetered is meteredNow, remembered for meteredFresh in STATE/netstats/network.json.
func cachedMetered(state string, now time.Time) (bool, string) {
	path := filepath.Join(netstats.Dir(state), "network.json")
	var c struct {
		At      int64  `json:"at"`
		Metered bool   `json:"metered"`
		Why     string `json:"why"`
	}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &c) == nil {
		if age := now.UnixMilli() - c.At; age >= 0 && age < meteredFresh.Milliseconds() {
			return c.Metered, c.Why
		}
	}
	c.At = now.UnixMilli()
	c.Metered, c.Why = meteredNow(state)
	if b, err := json.Marshal(c); err == nil && os.MkdirAll(netstats.Dir(state), 0o700) == nil {
		if tmp, err := os.CreateTemp(netstats.Dir(state), ".network.json.*.tmp"); err == nil {
			_, werr := tmp.Write(b)
			if cerr := tmp.Close(); werr == nil && cerr == nil && os.Rename(tmp.Name(), path) == nil {
				return c.Metered, c.Why
			}
			_ = os.Remove(tmp.Name())
		}
	}
	return c.Metered, c.Why
}

// startTrafficHistory keeps the hourly samples behind Home's 24 h and 7 day totals while the
// app is closed. On Android the terminal's share needs the app UID's counts, which only the
// app can read: the agent asks for them on stderr ({"uid_traffic":true}) and the app answers
// on stdin ({"uid_rx":N,"uid_tx":N}). A sample is skipped when no answer comes.
func startTrafficHistory(ctx context.Context, state string) {
	var ask func() *[2]int64
	if runtime.GOOS == "android" {
		if os.Getenv("COVEY_DIRECT_AGENT") == "1" {
			return // the main agent samples
		}
		replies := make(chan [2]int64, 1)
		go func() {
			lines := bufio.NewScanner(os.Stdin)
			for lines.Scan() {
				var m struct {
					Rx      *int64  `json:"uid_rx"`
					Tx      *int64  `json:"uid_tx"`
					Key     *string `json:"hub_device_key"`
					KeyFail *string `json:"hub_device_key_error"`
				}
				if json.Unmarshal(lines.Bytes(), &m) != nil {
					continue
				}
				if m.Key != nil || m.KeyFail != nil {
					takeDeviceKey(m.Key, m.KeyFail)
					continue
				}
				if m.Rx == nil || m.Tx == nil || *m.Rx < 0 || *m.Tx < 0 {
					continue
				}
				select {
				case replies <- [2]int64{*m.Rx, *m.Tx}:
				default:
				}
			}
		}()
		var asking sync.Mutex // the history and the busy watch share one question channel
		ask = func() *[2]int64 {
			asking.Lock()
			defer asking.Unlock()
			select {
			case <-replies: // a late answer to an earlier question
			default:
			}
			fmt.Fprintln(os.Stderr, `{"uid_traffic":true}`)
			select {
			case v := <-replies:
				return &v
			case <-time.After(5 * time.Second):
				return nil
			case <-ctx.Done():
				return nil
			}
		}
	}
	if ask != nil {
		go markTerminalBusy(ctx, state, ask)
	}
	go func() {
		tick := time.NewTicker(15 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			var uid *[2]int64
			if ask != nil {
				if uid = ask(); uid == nil {
					continue
				}
			}
			_, _ = netstats.ReadUID(state, uid)
		}
	}()
}
