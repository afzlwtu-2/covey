// Live check (COVEY_LIVE_AGY=1): two Antigravity accounts read their limits at once, each through its own private keyring.
package agentchat

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgyKeyringLive(t *testing.T) {
	accounts := strings.Fields(os.Getenv("COVEY_LIVE_AGY"))
	if len(accounts) < 2 {
		t.Skip("set COVEY_LIVE_AGY to two aisw Antigravity profiles")
	}
	m := &Manager{State: t.TempDir(), Launcher: &Launcher{}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	for _, a := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env, hold, err := m.agyAccountEnv(ctx, a)
			if err != nil {
				t.Errorf("%s: %v", a, err)
				return
			}
			defer hold()
			cmd, err := m.Launcher.command(ctx, Provider{ID: "agy", Name: "agy", Command: []string{"agy"}, Env: env}, t.TempDir(), "usage", "--json")
			if err != nil {
				t.Error(err)
				return
			}
			b, _ := cmd.CombinedOutput()
			out := string(b)
			if i := strings.IndexByte(out, '{'); i >= 0 {
				t.Logf("%s: %d limits", a, len(agyLimits([]byte(out[i:]))))
			} else {
				t.Logf("%s: %s", a, lastLines(strings.TrimSpace(out), 1))
			}
		}()
	}
	wg.Wait()
	m.stopKeyrings()
}
