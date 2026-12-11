// Live check (COVEY_LIVE_SMOKE="claude codex …"): runs Covey's protocol check against the installed CLIs.
package agentchat

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSmokeLive(t *testing.T) {
	list := strings.Fields(os.Getenv("COVEY_LIVE_SMOKE"))
	if len(list) == 0 {
		t.Skip("set COVEY_LIVE_SMOKE to agent IDs")
	}
	m := NewManager(t.TempDir(), &Launcher{})
	m.NoKeeper = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for _, p := range list {
		rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Minute)
		r := m.RunSmoke(rctx, p)
		rcancel()
		t.Logf("%s %s (account %q): ok=%v %.0fs passed=%v error=%q unknown=%v", p, r.Version, r.Account, r.OK, r.Seconds, r.Passed, r.Error, r.Unknown)
	}
}
