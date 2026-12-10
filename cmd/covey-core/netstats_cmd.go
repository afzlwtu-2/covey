// Covey-only traffic accounting for CLI processes and the `netstats` command the Home traffic card reads.
package main

import (
	"errors"
	"strconv"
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

// startTrafficFlush records this process's counters every 15 s so a long SSH
// session or transfer shows up while it runs; the returned func flushes once more.
func startTrafficFlush(state string) func() {
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(15 * time.Second)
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
	var uid *[2]int64
	switch len(args) {
	case 0:
	case 2:
		rx, err1 := strconv.ParseInt(args[0], 10, 64)
		tx, err2 := strconv.ParseInt(args[1], 10, 64)
		if err1 != nil || err2 != nil || rx < 0 || tx < 0 {
			return errors.New("netstats [UID_RX_BYTES UID_TX_BYTES]")
		}
		uid = &[2]int64{rx, tx}
	default:
		return errors.New("netstats [UID_RX_BYTES UID_TX_BYTES]")
	}
	_ = netstats.Flush(state)
	snap, err := netstats.ReadUID(state, uid)
	if err != nil {
		return err
	}
	return output(snap)
}
