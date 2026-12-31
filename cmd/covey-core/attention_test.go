package main

import (
	"context"
	"covey/internal/alerts"
	"sync"
	"testing"
	"time"
)

func TestAttentionListAddsReplacesAndClears(t *testing.T) {
	state := t.TempDir()
	now := time.Now().UnixMilli()
	_ = attentionAdd(state, "|c1", attentionEntry{Title: "Claude needs you", Page: "chat:|c1", At: now - 1000})
	_ = attentionAdd(state, "p1|c2", attentionEntry{Title: "Codex asks", Page: "chat:p1|c2", At: now})
	_ = attentionAdd(state, "|c1", attentionEntry{Title: "Claude again", Page: "chat:|c1", At: now + 1000})
	l := attentionList(state)
	if len(l) != 2 || l[0].Key != "|c1" || l[0].Title != "Claude again" || l[1].Key != "p1|c2" {
		t.Fatalf("list: %+v", l)
	}
	_ = attentionRemove(state, "|c1")
	if l := attentionList(state); len(l) != 1 || l[0].Key != "p1|c2" {
		t.Fatalf("after clear: %+v", l)
	}
	// Entries whose chat never said it was answered age out.
	_ = attentionAdd(state, "old", attentionEntry{At: time.Now().Add(-7 * time.Hour).UnixMilli()})
	if l := attentionList(state); len(l) != 1 {
		t.Fatalf("old entry kept: %+v", l)
	}
}

func TestDesktopAlertClearsAttentionWithoutDBus(t *testing.T) {
	state := t.TempDir()
	// Question adds an attention entry; KindClear removes it even with no session bus.
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: question", Kind: alerts.KindQuestion})
	if l := attentionList(state); len(l) != 1 || l[0].Key != "|c9" {
		t.Fatalf("after question: %+v", l)
	}
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: question", Kind: alerts.KindClear})
	if l := attentionList(state); len(l) != 0 {
		t.Fatalf("after clear: %+v", l)
	}
	// A finished alert supersedes an older waiting alert for the same chat.
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: approval", Kind: alerts.KindApproval})
	if l := attentionList(state); len(l) != 1 {
		t.Fatalf("after approval: %+v", l)
	}
	desktopAlert(state, alerts.Alert{Chat: "c9", Title: "Codex: done", Kind: alerts.KindDone})
	if l := attentionList(state); len(l) != 0 {
		t.Fatalf("after done: %+v", l)
	}
}

func TestNotificationDismissStopsAlarmAndClearsAttention(t *testing.T) {
	state := t.TempDir()
	key := "|chat-loop"
	_ = attentionAdd(state, key, attentionEntry{Title: "Loop stopped", Page: "chat:|chat-loop", At: time.Now().UnixMilli()})
	chimeStopped := false
	ringStopped := false

	desktopMu.Lock()
	desktopIDs[key] = 77
	desktopNotifs[77] = desktopNotif{state: state, key: key, page: "chat:|chat-loop", kind: alerts.KindAttention}
	desktopChimeCancel = func() { chimeStopped = true }
	desktopMu.Unlock()

	// Dismissing the notification (reason=2) stops the repeating chime and clears attention.json.
	handleDesktopNotifSignal(nil, "org.freedesktop.Notifications.NotificationClosed", 77, 2, "")
	if !chimeStopped {
		t.Fatal("expected NotificationClosed to stop active desktop chime")
	}
	if l := attentionList(state); len(l) != 0 {
		t.Fatalf("expected attention cleared on notification dismiss, got %+v", l)
	}

	// Dismissing a ring notification stops desktopRing immediately.
	desktopRinging.Lock()
	desktopRinging.notify = 88
	desktopRinging.stop = func() { ringStopped = true }
	desktopRinging.Unlock()
	handleDesktopNotifSignal(nil, "org.freedesktop.Notifications.NotificationClosed", 88, 2, "")
	if !ringStopped {
		t.Fatal("expected NotificationClosed to stop active desktop ring")
	}

	// Passive timeout expiry (reason=1) on a question keeps the waiting badge until answered or dismissed.
	qKey := "|chat-q"
	_ = attentionAdd(state, qKey, attentionEntry{Title: "Question", Page: "chat:|chat-q", At: time.Now().UnixMilli()})
	desktopMu.Lock()
	desktopIDs[qKey] = 99
	desktopNotifs[99] = desktopNotif{state: state, key: qKey, page: "chat:|chat-q", kind: alerts.KindQuestion}
	desktopMu.Unlock()
	handleDesktopNotifSignal(nil, "org.freedesktop.Notifications.NotificationClosed", 99, 1, "")
	if l := attentionList(state); len(l) != 1 || l[0].Key != qKey {
		t.Fatalf("expected passive timeout on question to keep attention badge, got %+v", l)
	}
}

func TestDesktopAlertChimesWithoutDBusAndSerializesOverlap(t *testing.T) {
	state := t.TempDir()
	var gotTimes []int
	prevAsync := desktopChimeAsync
	desktopChimeAsync = func(_ string, times int, _ func()) { gotTimes = append(gotTimes, times) }
	defer func() { desktopChimeAsync = prevAsync }()

	desktopAlert(state, alerts.Alert{Chat: "pin1", Title: "Claude: Needs a credential", Kind: alerts.KindAttention})
	if len(gotTimes) != 1 || gotTimes[0] != 5 {
		t.Fatalf("expected KindAttention without D-Bus to trigger repeating chime, got %v", gotTimes)
	}

	// Overlapping chimes: cancelling an active chime must never drop the new chime.
	prevPlay := desktopPlaySound
	defer func() { desktopPlaySound = prevPlay }()
	firstStarted := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	desktopPlaySound = func(ctx context.Context, _ string) bool {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			close(firstStarted)
			<-ctx.Done()
			time.Sleep(15 * time.Millisecond)
			return false
		}
		return true
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		desktopChime(state, 1, nil)
	}()
	<-firstStarted
	desktopChime(state, 1, nil)
	wg.Wait()
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("expected second chime to play after cancelling first, got %d plays", gotCalls)
	}
}

func TestParseKeyboardInterruptCount(t *testing.T) {
	sample := []byte("" +
		"           CPU0       CPU1       CPU2\n" +
		"   0:        10          0          0   IO-APIC   2-edge      timer\n" +
		"   1:         5       1000         20   IR-IO-APIC 1-edge     i8042\n" +
		"  12:         0        300          0   IR-IO-APIC 12-edge    i8042\n")
	got, ok := parseKeyboardInterruptCount(sample)
	if !ok || got != 1325 {
		t.Fatalf("parseKeyboardInterruptCount = (%d, %v), want (1325, true)", got, ok)
	}
}
