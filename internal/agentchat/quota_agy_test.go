// Tests that Antigravity's limits are read in the background at most every agyQuotaEvery when the read needs the owner's home, while the owner's refresh and a failed read are not held back.
package agentchat

import (
	"testing"
	"time"
)

func TestAgyLimitsAreReadLessOften(t *testing.T) {
	m, _ := newTestManager(t)
	m.agyFullReads.Store(true)
	n := map[string]int{}
	read := func(key, fail string) func() Quota {
		return func() Quota { n[key]++; return Quota{Error: fail} }
	}
	ago := func(key string, d time.Duration) {
		m.quotaMu.Lock()
		m.quotaChecked[key] = time.Now().Add(-d)
		m.quotaMu.Unlock()
	}
	for _, key := range []string{"agy/a", "codex/a"} {
		m.cachedQuota(key, quotaStale, read(key, ""))
		ago(key, 3*time.Minute)
		m.cachedQuota(key, quotaStale, read(key, ""))
	}
	if n["agy/a"] != 1 || n["codex/a"] != 2 {
		t.Fatalf("background reads: %v", n)
	}
	m.cachedQuota("agy/a", quotaFresh, read("agy/a", "offline"))
	if n["agy/a"] != 2 {
		t.Fatal("the owner's refresh did not read")
	}
	ago("agy/a", 3*time.Minute)
	m.cachedQuota("agy/a", quotaStale, read("agy/a", ""))
	if n["agy/a"] != 3 {
		t.Fatal("a failed read was kept as long as a good one")
	}
	ago("agy/a", agyQuotaEvery+time.Second)
	m.cachedQuota("agy/a", quotaStale, read("agy/a", ""))
	if n["agy/a"] != 4 {
		t.Fatal("never read again")
	}
	// From the small home a read is cheap, so it follows the usual interval.
	m.agyFullReads.Store(false)
	ago("agy/a", 3*time.Minute)
	m.cachedQuota("agy/a", quotaStale, read("agy/a", ""))
	if n["agy/a"] != 5 {
		t.Fatal("a cheap read was held back")
	}
}
