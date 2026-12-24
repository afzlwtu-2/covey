// Tests for loop chats that wait for quota and for fallback chats that move back to a metered agent.
package agentchat

import (
	"testing"
	"time"
)

func setQuota(m *Manager, provider string, used float64) {
	m.quotaMu.Lock()
	m.quotas[accountKey(provider, "")] = Quota{Provider: provider, Updated: time.Now().Unix() + 1,
		Limits: []Limit{{Window: "5h", UsedPercent: used, ResetsAt: time.Now().Add(time.Hour).Unix()}, {Window: "week", UsedPercent: 40}}}
	m.quotaMu.Unlock()
}

func TestLoopWaitsForQuotaAndContinuesInPlace(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hit the limit", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	waiting, items := waitFor(t, m, info.ID, "quota wait", func(i Info, _ []Item) bool { return i.QuotaWait != 0 })
	if !waiting.Loop || waiting.Next != "" {
		t.Fatalf("the loop must stay on and wait: %#v", waiting)
	}
	if !findText(items, KindNotice, "The loop waits") {
		t.Fatalf("no wait notice: %#v", items)
	}
	// Still at the limit: the check keeps waiting and says why.
	m.quotaTick()
	if i := mustInfo(t, m, info.ID); i.QuotaWait == 0 || !i.Loop || i.QuotaWhy == "" {
		t.Fatalf("stopped waiting too early: %#v", i)
	}
	setQuota(m, "fake-acp", 10)
	m.quotaTick()
	got, items := waitFor(t, m, info.ID, "resume", func(i Info, items []Item) bool {
		return i.QuotaWait == 0 && findText(items, KindNotice, "has quota again. The loop continues")
	})
	if got.Next != "" {
		t.Fatalf("the chat's own agent has quota, so it continues in place: %#v", got)
	}
	_ = items
	stop := false
	_, _ = m.Configure(info.ID, ConfigRequest{Loop: &stop})
	_ = m.Stop(info.ID)
}

func TestLoopWaitsThenMovesToThePlanAgentWithQuota(t *testing.T) {
	m, _ := newTestManager(t)
	setQuota(m, "codex", 100)
	plan := &Plan{Targets: []Target{{Provider: "fake-acp"}, {Provider: "codex"}}}
	info, err := m.Create(CreateRequest{Cwd: t.TempDir(), Prompt: "hit the limit", Loop: true, Plan: plan, Interaction: ModeUnattended, Mode: CoveyYOLO})
	if err != nil {
		t.Fatal(err)
	}
	waiting, _ := waitFor(t, m, info.ID, "quota wait", func(i Info, _ []Item) bool { return i.QuotaWait != 0 })
	if !waiting.Loop || waiting.Next != "" {
		t.Fatalf("every agent is full, so the loop waits: %#v", waiting)
	}
	setQuota(m, "codex", 5)
	m.quotaTick()
	old, _ := waitFor(t, m, info.ID, "move", func(i Info, _ []Item) bool { return i.Next != "" })
	if old.Loop || old.QuotaWait != 0 {
		t.Fatalf("old chat: %#v", old)
	}
	next, _ := waitFor(t, m, old.Next, "codex chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "has quota again") && i.Status != StatusStarting
	})
	if next.Provider != "codex" || !next.Loop {
		t.Fatalf("next: %#v", next)
	}
	stop := false
	_, _ = m.Configure(next.ID, ConfigRequest{Loop: &stop})
	_ = m.Stop(next.ID)
}

func TestFallbackLoopMovesBackInTheMiddleOfATurn(t *testing.T) {
	m, _ := newTestManager(t)
	m.quotaMu.Lock()
	m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix() + 1,
		Limits: []Limit{{Window: "week", UsedPercent: 100, ResetsAt: time.Now().Add(time.Hour).Unix()}}}
	m.quotaMu.Unlock()
	plan := &Plan{Targets: []Target{{Provider: "codex"}}, Fallback: &Target{Provider: "fake-acp"}}
	info, err := m.Create(CreateRequest{Cwd: t.TempDir(), Prompt: "edit please", Loop: true, Plan: plan, Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	if info.Provider != "fake-acp" {
		t.Fatalf("every metered agent is full, so the chat starts on the fallback, got %s", info.Provider)
	}
	// The fallback waits on a permission: a turn in progress.
	waitFor(t, m, info.ID, "turn in progress", func(i Info, _ []Item) bool { return i.Status == StatusWaiting })
	// Codex still full: nothing moves.
	m.quotaTick()
	if i := mustInfo(t, m, info.ID); i.Next != "" {
		t.Fatalf("moved while codex was full: %#v", i)
	}
	setQuota(m, "codex", 5)
	m.quotaTick()
	old, _ := waitFor(t, m, info.ID, "move back", func(i Info, _ []Item) bool { return i.Next != "" })
	if old.Live || old.Loop {
		t.Fatalf("the fallback must stop: %#v", old)
	}
	next, _ := waitFor(t, m, old.Next, "codex chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "stopped in the middle of its turn") && i.Status != StatusStarting
	})
	if next.Provider != "codex" || !next.Loop || next.Plan == nil {
		t.Fatalf("next: %#v", next)
	}
	stop := false
	_, _ = m.Configure(next.ID, ConfigRequest{Loop: &stop})
	_ = m.Stop(next.ID)
}

func TestTurningTheLoopOffEndsTheQuotaWait(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hit the limit", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "quota wait", func(i Info, _ []Item) bool { return i.QuotaWait != 0 })
	stop := false
	got, err := m.Configure(info.ID, ConfigRequest{Loop: &stop})
	if err != nil || got.QuotaWait != 0 || got.Loop {
		t.Fatalf("%v %#v", err, got)
	}
	_ = m.Stop(info.ID)
}

func TestOneSigninContinuesWhenItsLimitRefreshes(t *testing.T) {
	m, _ := newTestManager(t)
	// Another sign-in with room must not be used: the chat stays on its own.
	if err := m.SaveSettings(Settings{Failover: []Target{{Provider: "codex"}}}); err != nil {
		t.Fatal(err)
	}
	setQuota(m, "codex", 5)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hit the limit"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "the limit", func(i Info, items []Item) bool {
		return !i.busy() && i.Status != StatusStarting && len(items) > 0 && items[len(items)-1].Kind == KindError
	})
	if i := mustInfo(t, m, info.ID); i.QuotaWait != 0 {
		t.Fatalf("waits without being asked: %#v", i)
	}
	// Turned on after the chat stopped: it waits from now on. Off ends the wait, on starts it.
	for _, on := range []bool{true, false, true} {
		got, err := m.Configure(info.ID, ConfigRequest{WaitQuota: &on})
		if err != nil || got.WaitQuota != on || (got.QuotaWait != 0) != on || got.Loop || got.Failover {
			t.Fatalf("%v: %v %#v", on, err, got)
		}
	}
	setQuota(m, "fake-acp", 100)
	m.quotaTick()
	if i := mustInfo(t, m, info.ID); i.QuotaWait == 0 || i.Next != "" {
		t.Fatalf("must keep waiting on its own sign-in: %#v", i)
	}
	setQuota(m, "fake-acp", 10)
	m.quotaTick()
	// "continue" hits the fake agent's normal reply, or its limit again: either way it was sent.
	got, _ := waitFor(t, m, info.ID, "resume", func(i Info, items []Item) bool {
		return findText(items, KindNotice, "has quota again. The work continues") && findText(items, KindUser, "continue")
	})
	if got.Next != "" {
		t.Fatalf("moved to another agent: %#v", got)
	}
	_ = m.Stop(info.ID)
}

func mustInfo(t *testing.T, m *Manager, id string) Info {
	t.Helper()
	s, err := m.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Info()
}
