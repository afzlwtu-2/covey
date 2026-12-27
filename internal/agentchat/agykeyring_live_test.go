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

// COVEY_LIVE_AGY_KEYRING=<keyring.json>: one account's limits through agyQuota's own small
// home, from a temporary copy of its keyring file.
func TestAgyQuotaLive(t *testing.T) {
	src := os.Getenv("COVEY_LIVE_AGY_KEYRING")
	if src == "" {
		t.Skip("set COVEY_LIVE_AGY_KEYRING to an Antigravity keyring file")
	}
	m := &Manager{State: t.TempDir(), Launcher: &Launcher{}}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, m.agyKeyringFile("live"), string(b))
	defer m.stopKeyrings()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	limits, _, err := m.agyQuota(ctx, Provider{ID: "agy", Name: "agy", Command: []string{"agy"}}, "live")
	t.Logf("%d limits in %s, full home needed: %v, err: %v", len(limits), time.Since(start).Round(time.Millisecond), m.agyFullReads.Load(), err)
	if err != nil || m.agyFullReads.Load() {
		t.Fail()
	}
}
