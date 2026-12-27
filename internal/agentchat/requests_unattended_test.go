// Tests for blocked requests of unattended chats: every one is answered with its recommended option and the chat told, while attended chats, repeated questions and undeliverable answers still wait for the owner.
package agentchat

import (
	"strings"
	"testing"
	"time"
)

func toldTexts(s *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, it := range s.items {
		if it.Kind == KindUser {
			b.WriteString(it.Text + "\n---\n")
		}
	}
	return b.String()
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out: " + what)
		}
	}
}

func TestUnattendedBlockedRequestsAreAnswered(t *testing.T) {
	m, _ := newTestManager(t)
	alerts := make(chan Attention, 20)
	m.OnAttention = func(a Attention) {
		if a.Request == RequestQuestion {
			alerts <- a
		}
	}
	s := newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusWorking, Interaction: ModeUnattended})
	m.registerChat(s)
	_, l, body := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[
		{"title":"TV player","status":"blocked","note":"Install the tested update?","options":["Yes, TV and phones","TV only"]},
		{"title":"Subtitles","status":"blocked","note":"Which font?","options":["Large","Small (Recommended)"]},
		{"title":"Naming","status":"blocked","note":"What should it be called?"}]}`, "")
	if len(l.Items) != 3 {
		t.Fatal(body)
	}
	for i, want := range []string{"Answer: Yes, TV and phones (chosen by Covey", "Answer: Small (Recommended) (chosen by Covey", "Answer: No answer from the owner: use your best judgment"} {
		if r := l.Items[i]; r.Status != TrackPending || len(r.Options) != 0 || !strings.HasPrefix(r.Note, want) {
			t.Fatalf("item %d: %+v", i, r)
		}
	}
	until(t, "the chat was not told", func() bool { return toldTexts(s) != "" })
	if got := toldTexts(s); strings.Count(got, "---") != 1 || !strings.Contains(got, "request #1 (TV player): Yes, TV and phones") ||
		!strings.Contains(got, "request #2 (Subtitles): Small") || !strings.Contains(got, "request #3 (Naming)") || !strings.Contains(got, "unattended") {
		t.Fatalf("told: %q", got)
	}
	if len(alerts) != 0 {
		t.Fatalf("the owner was alerted: %+v", <-alerts)
	}

	// The same question again means Covey's answer did not help: it waits for the owner.
	ask := func(note string) TrackedRequest {
		t.Helper()
		_, l, _ := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"id":1,"status":"blocked","note":"`+note+`","options":["Yes","No"]}]}`, "")
		return l.Items[0]
	}
	if r := ask("Install the tested update?"); r.Status != TrackBlocked || len(r.Options) != 2 || len(alerts) != 1 {
		t.Fatalf("repeated question: %+v, %d alerts", r, len(alerts))
	}
	// So does a request that keeps asking new ones, until the owner has touched it.
	if ask("Second?").Status != TrackPending || ask("Third?").Status != TrackPending || ask("Fourth?").Status != TrackBlocked {
		t.Fatal("the number of answers per request is not limited")
	}
	requestsCall(t, m, "POST", "/sessions/a/requests", `{"items":[{"id":1,"status":"pending"}]}`, "")
	if ask("Fifth?").Status != TrackPending {
		t.Fatal("not answered after the owner was there")
	}
}

func TestUndeliverableAutoAnswerWaitsForTheOwner(t *testing.T) {
	m, _ := newTestManager(t)
	alerts := make(chan Attention, 5)
	m.OnAttention = func(a Attention) { alerts <- a }
	// A chat this manager does not have cannot be told.
	info := Info{ID: "gone", Provider: "claude", Cwd: t.TempDir(), Interaction: ModeUnattended}
	scope := requestScope(info)
	other := newSession(m, Info{ID: "other", Provider: "claude", Cwd: info.Cwd, Status: StatusSleeping})
	m.registerChat(other)
	title, note, blocked, options := "Deploy", "May I?", TrackBlocked, []string{"Yes", "No"}
	if _, err := m.ChangeRequests(scope, &info, []RequestChange{{Title: &title, Note: &note, Status: &blocked, Options: &options}}, false); err != nil {
		t.Fatal(err)
	}
	until(t, "the request stayed answered", func() bool {
		r := m.TrackedRequests(scope).Items[0]
		return r.Status == TrackBlocked && r.Note == note && len(r.Options) == 2
	})
	select {
	case <-alerts:
	case <-time.After(5 * time.Second):
		t.Fatal("the owner was not alerted")
	}
}
