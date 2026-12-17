// Tests that an attended question waits while the owner is still typing an answer.
package agentchat

import (
	"context"
	"testing"
	"time"
)

func TestAttendedQuestionWaitsWhileOwnerTypes(t *testing.T) {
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
	waitFor(t, m, info.ID, "question", func(i Info, items []Item) bool { return openRequest(items) != nil })
	// Typing for three answer windows keeps the question open.
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if err := m.OwnerTyping(info.ID); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := m.Get(info.ID)
	if ev := s.Events(context.Background(), 0, 0); openRequest(ev.Items) == nil {
		t.Fatal("Covey answered while the owner was typing")
	}
	// Stopped typing: answered after one window.
	waitFor(t, m, info.ID, "answered for the owner", func(i Info, items []Item) bool {
		return openRequest(items) == nil && findText(items, KindNotice, "Covey answered for you")
	})
	if err := m.OwnerTyping("no-such-chat"); err == nil {
		t.Fatal("typing in an unknown chat was accepted")
	}
}
