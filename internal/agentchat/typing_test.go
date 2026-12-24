// Tests that an attended question counts down to Covey's answer, and that the first keystroke or pick stops that for good.
package agentchat

import (
	"context"
	"testing"
	"time"
)

func TestTypingStopsTheAnswerTimer(t *testing.T) {
	m, _ := newTestManager(t)
	set := m.Settings()
	set.AnswerAfter = 1
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "please ask me", Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "question", func(i Info, items []Item) bool { return openRequest(items) != nil })
	if r := openRequest(items).Request; r.AnswerAt <= time.Now().UnixMilli() || r.AnswerHeld {
		t.Fatalf("no countdown on the question: at %d held %v", r.AnswerAt, r.AnswerHeld)
	}
	// One keystroke stops the timer: the question outlives several answer windows.
	if err := m.OwnerTyping(info.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	s, _ := m.Get(info.ID)
	req := openRequest(s.Events(context.Background(), 0, 0).Items)
	if req == nil {
		t.Fatal("Covey answered although the owner had started to")
	}
	if req.Request.AnswerAt != 0 || !req.Request.AnswerHeld {
		t.Fatalf("the countdown still shows: at %d held %v", req.Request.AnswerAt, req.Request.AnswerHeld)
	}
	if err := m.OwnerTyping("no-such-chat"); err == nil {
		t.Fatal("typing in an unknown chat was accepted")
	}
}

func TestAttendedQuestionIsAnsweredWhenNobodyTypes(t *testing.T) {
	m, _ := newTestManager(t)
	set := m.Settings()
	set.AnswerAfter = 1
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "please ask me", Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "answered for the owner", func(i Info, items []Item) bool {
		return openRequest(items) == nil && findText(items, KindNotice, "Covey answered for you")
	})
}
