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
		{"title":"TV player","status":"blocked","note":"Which screens get the new player?","options":["All of them","Home only"]},
		{"title":"Subtitles","status":"blocked","note":"Which font?","options":["Large","Small (Recommended)"]},
		{"title":"Naming","status":"blocked","note":"What should it be called?"}]}`, "")
	if len(l.Items) != 3 {
		t.Fatal(body)
	}
	for i, want := range []string{"Answer: All of them (chosen by Covey", "Answer: Small (Recommended) (chosen by Covey", "Answer: No answer from the owner: use your best judgment"} {
		if r := l.Items[i]; r.Status != TrackPending || len(r.Options) != 0 || !strings.HasPrefix(r.Note, want) {
			t.Fatalf("item %d: %+v", i, r)
		}
	}
	until(t, "the chat was not told", func() bool { return toldTexts(s) != "" })
	if got := toldTexts(s); strings.Count(got, "---") != 1 || !strings.Contains(got, "request #1 (TV player): [automatic, ") ||
		!strings.Contains(got, "Z, no owner answer] Small") || !strings.Contains(got, "request #3 (Naming)") || !strings.Contains(got, "unattended") {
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
	if r := ask("Which screens get the new player?"); r.Status != TrackBlocked || len(r.Options) != 2 || len(alerts) != 1 {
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
	title, note, blocked, options := "Colours", "Dark?", TrackBlocked, []string{"Yes", "No"}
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

func TestOnlyTheOwnerPermitsRealDevices(t *testing.T) {
	opts := func(labels ...string) (o []QOption) {
		for _, l := range labels {
			o = append(o, QOption{Label: l})
		}
		return o
	}
	for _, c := range []struct {
		q    Question
		want string // "" = an ordinary question
	}{
		{Question{Question: "May I build and install the tested Media Hub updates on your TV and both phones?", Options: opts("Yes, TV and phones", "TV only", "Leave it for later")}, notApproved},
		{Question{Question: "Shall I test this on the POCO?", Options: opts("Yes (Recommended)", "No")}, notApproved},
		{Question{Question: "Where should I test it?", Options: opts("POCO phone (Recommended)", "Waydroid")}, "Waydroid"},
		{Question{Question: "Where now?", Options: opts("Deploy to the web server", "Wait")}, notApproved},
		{Question{Question: "Go on?", Options: opts("Yes, push it", "Not now")}, notApproved},
		{Question{Header: "Release 0.4", Question: "Ready?"}, notApproved},
		{Question{Question: "Should push notifications be on?", Options: opts("Yes", "No")}, ""},
		{Question{Question: "Should the phone layout have two columns?", Options: opts("Yes", "No")}, ""},
		{Question{Question: "Which tests do I write first?", Options: opts("Login", "Search")}, ""},
	} {
		if got, needed := OwnerOnlyAnswer(c.q); got != c.want || needed != (c.want != "") {
			t.Errorf("%q: %q %v", c.q.Question, got, needed)
		}
	}
	// Neither unattended nor a timeout gives the permission.
	r := Request{Questions: []Question{{ID: "0", Question: "Install it on your phone?", Options: opts("Yes (Recommended)", "No")}}}
	for _, waited := range []time.Duration{0, 2 * time.Minute} {
		if a := defaultAnswer(r, ModeUnattended, waited).Answers["0"][0]; !strings.HasPrefix(a, "Not approved") || !strings.Contains(a, "(chosen by Covey") {
			t.Fatalf("after %s: %q", waited, a)
		}
	}

	// In the panel it waits for the owner, who is alerted, while the chat goes on.
	m, _ := newTestManager(t)
	alerts := make(chan Attention, 5)
	m.OnAttention = func(a Attention) {
		if a.Request == RequestQuestion {
			alerts <- a
		}
	}
	s := newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusWorking, Interaction: ModeUnattended})
	m.registerChat(s)
	body := `{"agent":true,"items":[{"title":"TV player","status":"blocked","note":"Install it on your TV?","options":["Yes","No"]}]}`
	_, l, _ := requestsCall(t, m, "POST", "/sessions/a/requests", body, "")
	if it := l.Items[0]; it.Status != TrackBlocked || len(it.Options) != 2 || it.Note != "Install it on your TV?" || len(alerts) != 1 {
		t.Fatalf("%+v, %d alerts", it, len(alerts))
	}
	until(t, "the chat was not told", func() bool { return toldTexts(s) != "" })
	if got := toldTexts(s); !strings.Contains(got, "Z, no owner answer] Not approved") || !strings.Contains(got, "Waydroid") {
		t.Fatalf("told: %q", got)
	}
	if err := m.AlertAnswer(AlertAgent("a", "tracked-1"), "1", ""); err != nil {
		t.Fatal(err)
	}
	until(t, "the owner's yes did not arrive", func() bool { return strings.Contains(toldTexts(s), "request #1 (TV player): Yes") })
}

// Feedback #9: the owner's answer and Covey's can never be taken for each other, the owner's
// replaces the automatic one, and one still queued is withdrawn.
func TestTheOwnersAnswerReplacesTheAutomaticOne(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusWorking, Interaction: ModeUnattended})
	m.registerChat(s)
	requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[
		{"title":"TV player","status":"blocked","note":"Install it on your TV?","options":["Yes","No"]},
		{"title":"Font","status":"blocked","note":"Which font?","options":["Large","Small"]}]}`, "")
	until(t, "the chat was not told", func() bool { return toldTexts(s) != "" })
	// The stand-in agent answers that turn; its end would hand over the queue set below.
	until(t, "the turn did not end", func() bool { return s.Info().Live && s.Info().Status == StatusIdle })
	scope := requestScope(s.Info())
	r := m.TrackedRequests(scope).Items[0]
	if r.AnsweredBy != AnsweredByAuto || !strings.HasPrefix(r.Answer, "Not approved") || r.AnsweredAt == 0 {
		t.Fatalf("%+v", r)
	}
	// Both automatic answers still wait in the chat's queue when the owner answers the first.
	item := "auto"
	text := strings.TrimSuffix(toldTexts(s), "\n---\n")
	s.upsert(Item{ID: item, Kind: KindUser, Text: text, Queued: true})
	s.mu.Lock()
	s.queue = []queuedMsg{{text: text, item: item}, {text: "my own words about request #1", item: "own"}}
	s.mu.Unlock()
	_, l, _ := requestsCall(t, m, "POST", "/sessions/a/requests", `{"items":[{"id":1,"status":"pending","note":"Answer: Yes\nInstall it on your TV?"}]}`, "")
	if r := l.Items[0]; r.Answer != "Yes" || r.AnsweredBy != AnsweredByOwner || r.AnsweredFrom != fromPanel || r.ReplacedAt == 0 || r.Status != TrackPending {
		t.Fatalf("%+v", r)
	}
	queue := func() []queuedMsg {
		s.mu.Lock()
		defer s.mu.Unlock()
		return append([]queuedMsg(nil), s.queue...)
	}
	if q := queue(); len(q) != 2 || strings.Contains(q[0].text, "TV player") || !strings.Contains(q[0].text, "request #2 (Font): [automatic, ") {
		t.Fatalf("queue: %+v", q)
	}
	if it, _ := s.item(item); strings.Contains(it.Text, "TV player") {
		t.Fatalf("shown: %q", it.Text)
	}
	m.dropAutoAnswers([]*Session{s}, []int{2})
	if q := queue(); len(q) != 1 || q[0].item != "own" {
		t.Fatalf("queue: %+v", q)
	}
	// The agent's copy of the owner's message says whose it is, when, and what it replaces.
	for _, notes := range []bool{true, false} {
		m.OperatorNotes = func() bool { return notes }
		note := m.requestNote(s, "About request #1 (TV player): Yes")
		if !strings.Contains(note, "[owner, ") || !strings.Contains(note, "Z, from the panel]") || !strings.Contains(note, "replaces the automatic answer of ") {
			t.Fatalf("notes %v: %q", notes, note)
		}
		if note := m.requestNote(s, "Yes, and what about request #1?"); strings.Contains(note, "[owner, ") {
			t.Fatalf("not an answer: %q", note)
		}
	}
	// One that was not sent yet is not sent any more.
	before := toldTexts(s)
	m.tellAnswered(scope, s.Info(), []answeredRequest{{asked: r, answer: "Not approved", stamp: r.answerStamp()}})
	if got := toldTexts(s); got != before {
		t.Fatalf("told after the owner answered: %q", got)
	}
	// A new question starts without an answer from before.
	m.interactionAttended(t, s)
	_, l, _ = requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"id":1,"status":"blocked","note":"On both TVs?","options":["Yes","No"]}]}`, "")
	if r := l.Items[0]; r.Status != TrackBlocked || r.AnsweredBy != "" || r.Answer != "" {
		t.Fatalf("%+v", r)
	}
}

func (m *Manager) interactionAttended(t *testing.T, s *Session) {
	t.Helper()
	s.update(func(i *Info) { i.Interaction = ModeAttended })
	if got := m.interaction(s.Info()); got != ModeAttended {
		t.Fatal(got)
	}
}

// Feedback #10: a finished request that is opened again is marked, and the agent can tell
// whether the owner's panel has loaded it.
func TestReopenedRequestsAreMarkedAndThePanelReports(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusSleeping})
	m.registerChat(s)
	save := func(items string) TrackedRequest {
		t.Helper()
		_, l, body := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[`+items+`]}`, "")
		if len(l.Items) == 0 {
			t.Fatal(body)
		}
		return l.Items[0]
	}
	if r := save(`{"title":"One"}`); r.Reopened != 0 {
		t.Fatalf("a new request is not a reopened one: %+v", r)
	}
	save(`{"id":1,"status":"done"}`)
	if r := save(`{"id":1,"status":"pending"}`); r.Reopened == 0 || r.Status != TrackPending {
		t.Fatalf("%+v", r)
	}
	if r := save(`{"id":1,"status":"in_progress"}`); r.Reopened == 0 {
		t.Fatalf("the mark stays while it is open: %+v", r)
	}
	if _, l, _ := requestsCall(t, m, "GET", "/sessions/a/requests", "", ""); l.PanelAt != 0 {
		t.Fatal("the agent's own read counts as the owner's panel")
	}
	if _, l, _ := requestsCall(t, m, "GET", "/sessions/a/requests?panel=1", "", ""); l.PanelAt < l.Items[0].Updated {
		t.Fatalf("%+v", l)
	}
	if r := save(`{"id":1,"status":"done"}`); r.Reopened != 0 {
		t.Fatalf("%+v", r)
	}
}
