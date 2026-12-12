// Tests that a chat carries its sign-in's last limits readout and Claude Code's auto-compact point.
package agentchat

import (
	"testing"
	"time"
)

func TestChatCarriesItsSigninLimits(t *testing.T) {
	m, _ := newMeterManager(t)
	mine := newSession(m, Info{ID: "a", Provider: "meter", Account: "work"})
	other := newSession(m, Info{ID: "b", Provider: "meter", Account: "home"})
	m.mu.Lock()
	m.sessions["a"], m.sessions["b"] = mine, other
	m.mu.Unlock()
	week := []Limit{{Window: "week", UsedPercent: 30}}
	m.cachedQuota(accountKey("meter", "work"), time.Hour, func() Quota { return Quota{Provider: "meter", Limits: week} })
	if got := mine.Info().AccountLimits; len(got) != 1 || got[0].UsedPercent != 30 {
		t.Fatalf("chat of that sign-in: %+v", got)
	}
	if got := other.Info().AccountLimits; got != nil {
		t.Fatalf("another sign-in's chat got %+v", got)
	}
	seq := mine.Info().Seq
	m.shareLimits(accountKey("meter", "work"), week)
	if mine.Info().Seq != seq {
		t.Fatal("the same readout changed the chat again")
	}
	if got := m.cachedLimits("meter", "work"); len(got) != 1 {
		t.Fatalf("cached limits: %+v", got)
	}
	if got := m.cachedLimits("meter", "none"); got != nil {
		t.Fatalf("unknown sign-in: %+v", got)
	}
}

func TestClaudeCompactPoint(t *testing.T) {
	for _, c := range []struct {
		max, ahead, threshold int64
		on                    bool
		want                  int64
	}{
		{1000000, 400000, 967000, true, 400000},
		{200000, 0, 167000, true, 167000},
		{1000000, 400000, 967000, false, 0},
		{200000, 0, 200000, true, 0},
	} {
		if got := claudeCompactPoint(c.max, c.ahead, c.threshold, c.on); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}
