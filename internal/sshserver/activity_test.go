// Tests that shell and command sessions count as Terminal activity and file copies as files.
package sshserver

import (
	"context"
	"testing"

	"covey/internal/netstats"
)

func TestSessionService(t *testing.T) {
	for cmd, want := range map[string]string{
		"":                        netstats.ServiceTerminal,
		"uname -a":                netstats.ServiceTerminal,
		"internal-sftp":           netstats.ServiceFiles,
		"scp -t /tmp":             netstats.ServiceFiles,
		"/usr/bin/rsync --server": netstats.ServiceFiles,
		"tmux attach -t main":     netstats.ServiceTerminal,
	} {
		if got := sessionService(cmd); got != want {
			t.Errorf("%q = %s, want %s", cmd, got, want)
		}
	}
	if sessionPeer(WithPeer(context.Background(), "vivo")) != "vivo" {
		t.Fatal("peer lost")
	}
}
