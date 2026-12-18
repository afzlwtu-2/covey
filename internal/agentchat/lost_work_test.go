// Tests that background work keeps the agent alive, and that work lost with its process is recorded, announced and handed back.
package agentchat

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBackgroundWorkKeepsTheAgentAndIsHandedBackWhenLost(t *testing.T) {
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var alerts []Attention
	m.OnAttention = func(a Attention) { mu.Lock(); alerts = append(alerts, a); mu.Unlock() }
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "bghang"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := waitFor(t, m, info.ID, "idle with background work", func(i Info, _ []Item) bool {
		return i.Status == StatusIdle && i.Background == 1 && len(i.BackgroundTasks) == 1
	})
	if got.BackgroundTasks[0].Name != "sound agent" || got.BackgroundTasks[0].Since == 0 {
		t.Fatalf("tasks: %#v", got.BackgroundTasks)
	}
	if got.TurnRetries != 1 || !strings.Contains(got.RetryNote, "try 2 of 6") {
		t.Fatalf("retries %d %q", got.TurnRetries, got.RetryNote)
	}
	if !m.HasWorking() {
		t.Fatal("background work is not busy")
	}

	// The idle reaper leaves an agent with background work alone.
	old := IdleStop
	IdleStop = 0
	t.Cleanup(func() { IdleStop = old })
	s, _ := m.Get(info.ID)
	s.mu.Lock()
	s.lastUse = time.Now().Add(-time.Hour)
	s.mu.Unlock()
	m.stopIdle()
	if s.driver() == nil || !s.Info().Live {
		t.Fatal("idle reaper stopped an agent with background work")
	}

	// The process dies anyway: the work is recorded, announced and cleared.
	d := s.driver().(*claudeDriver)
	_ = d.cmd.Process.Kill()
	got, items := waitFor(t, m, info.ID, "lost work", func(i Info, _ []Item) bool { return i.LostWork != nil && !i.Live })
	if got.Background != 0 || got.LostWork.Count != 1 || len(got.LostWork.Tasks) != 1 || got.LostWork.Tasks[0] != "sound agent" ||
		!strings.Contains(got.LostWork.Reason, "exited") || !got.LostWork.Alerted {
		t.Fatalf("lost work: %#v background %d", got.LostWork, got.Background)
	}
	if !findTextContains(items, KindNotice, "The background task (sound agent) stopped at") {
		t.Fatalf("no notice: %#v", items[len(items)-1])
	}
	mu.Lock()
	n := len(alerts)
	failed := n > 0 && alerts[n-1].Failed && strings.Contains(alerts[n-1].Body, "sound agent")
	mu.Unlock()
	if !failed {
		t.Fatalf("alerts: %#v", alerts)
	}

	// The next message tells the agent first; the owner's message shows as typed.
	if err := m.Prompt(info.ID, "how is it going"); err != nil {
		t.Fatal(err)
	}
	got, items = waitFor(t, m, info.ID, "resumed", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "Resuming lost work")
	})
	if got.LostWork != nil || got.TurnRetries != 0 {
		t.Fatalf("after resume: %#v retries %d", got.LostWork, got.TurnRetries)
	}
	if !findText(items, KindUser, "how is it going") {
		t.Fatal("owner's message changed")
	}
}

func TestAgentRestartRecordsLostWorkAndAlertsAfterStart(t *testing.T) {
	m, state := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "bghang"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "background work", func(i Info, _ []Item) bool { return i.Status == StatusIdle && i.Background == 1 })
	s, _ := m.Get(info.ID)
	// What Run does when Covey's agent stops.
	s.noteLostWork("Covey's agent stopped or restarted")
	s.stopDriver()
	m.flush()
	if lw := s.Info().LostWork; lw == nil || lw.Alerted || lw.Reason != "Covey's agent stopped or restarted" {
		t.Fatalf("lost work: %#v", lw)
	}
	_ = s.save()

	// The next Covey agent alerts once it starts.
	m2 := NewManager(state, m.Launcher)
	m2.NoKeeper = true
	var mu sync.Mutex
	var alerts []Attention
	m2.OnAttention = func(a Attention) { mu.Lock(); alerts = append(alerts, a); mu.Unlock() }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m2.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(alerts)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(alerts) != 1 || !strings.Contains(alerts[0].Body, "Covey's agent stopped or restarted") {
		t.Fatalf("alerts after start: %#v", alerts)
	}
}

func findTextContains(items []Item, kind, text string) bool {
	for _, it := range items {
		if it.Kind == kind && strings.Contains(it.Text, text) {
			return true
		}
	}
	return false
}

// A Covey restart while a looping chat waits for its background work (an update's idle-gated
// restart, 2026-12-17): the stopping agent sends no "continue" that would die with it, the
// next agent resumes the loop with the lost-work note, and messages sent meanwhile are refused.
func TestLoopGoesOnAfterCoveyRestarts(t *testing.T) {
	m, state := newTestManager(t)
	old := loopResumeDelay
	loopResumeDelay = 100 * time.Millisecond
	t.Cleanup(func() { loopResumeDelay = old })
	m1, stop1 := startTestManager(state, m.Launcher)
	t.Cleanup(stop1)
	info, err := m1.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "bghang", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m1, info.ID, "loop waiting for background work", func(i Info, _ []Item) bool {
		return i.Status == StatusIdle && i.Background == 1 && i.Loop
	})
	stop1()
	if err := m1.Prompt(info.ID, "anyone there?"); !errors.Is(err, ErrBusy) {
		t.Fatalf("prompt while stopping: %v", err)
	}
	time.Sleep(1500 * time.Millisecond) // the loop polls every second
	s1, _ := m1.Get(info.ID)
	for _, it := range s1.Events(context.Background(), 0, 0).Items {
		if it.Kind == KindUser && it.Text != "bghang" {
			t.Fatalf("message sent while stopping: %q", it.Text)
		}
	}
	got := s1.Info()
	if !got.Loop || got.LostWork == nil || got.Status == StatusError {
		t.Fatalf("after stop: loop %v lost %#v status %s", got.Loop, got.LostWork, got.Status)
	}

	m2, stop2 := startTestManager(state, m.Launcher)
	t.Cleanup(stop2)
	_, items := waitFor(t, m2, info.ID, "loop resumed", func(_ Info, items []Item) bool {
		return findText(items, KindText, "Resuming lost work")
	})
	if !findText(items, KindNotice, "Loop resumed after Covey's agent restarted.") {
		t.Fatal("no resume notice")
	}
}
