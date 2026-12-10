// Covey-only traffic accounting for CLI processes and the `netstats` command the Home traffic card reads.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"time"

	"covey/internal/netstats"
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

// netstatsCommand prints Covey's own traffic since boot: `netstats [UID_RX UID_TX]`, where
// Android's app passes its UID's bytes since boot so the terminal's share can be worked out.
func netstatsCommand(state string, args []string) error {
	if len(args) == 1 && args[0] == "processes" {
		return output(terminalProcesses(context.Background()))
	}
	var uid *[2]int64
	switch len(args) {
	case 0:
	case 2:
		rx, err1 := strconv.ParseInt(args[0], 10, 64)
		tx, err2 := strconv.ParseInt(args[1], 10, 64)
		if err1 != nil || err2 != nil || rx < 0 || tx < 0 {
			return errors.New("netstats [UID_RX_BYTES UID_TX_BYTES] | netstats processes")
		}
		uid = &[2]int64{rx, tx}
	default:
		return errors.New("netstats [UID_RX_BYTES UID_TX_BYTES] | netstats processes")
	}
	_ = netstats.Flush(state)
	snap, err := netstats.ReadUID(state, uid)
	if err != nil {
		return err
	}
	return output(snap)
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
					Rx *int64 `json:"uid_rx"`
					Tx *int64 `json:"uid_tx"`
				}
				if json.Unmarshal(lines.Bytes(), &m) != nil || m.Rx == nil || m.Tx == nil || *m.Rx < 0 || *m.Tx < 0 {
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
