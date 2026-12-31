// Tests the owner's tracked requests: one list per project shared by its chats, statuses, limits on agents, what an agent's copy of a message says, and that the list survives a restart and a handoff.
package agentchat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func requestsCall(t *testing.T, m *Manager, method, path, body string, peer string) (int, RequestList, string) {
	t.Helper()
	r := httptest.NewRequest(method, Prefix+path, strings.NewReader(body))
	if peer != "" {
		r.Header.Set(PeerHeader, peer)
	}
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, r)
	var l RequestList
	_ = json.Unmarshal(w.Body.Bytes(), &l)
	return w.Code, l, w.Body.String()
}

func TestRequestsAreSharedByTheProjectsChats(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	chat := func(id, cwd string, quick bool) *Session {
		s := newSession(m, Info{ID: id, Provider: "claude", Title: "Chat " + id, Cwd: cwd, Quick: quick, Status: StatusSleeping})
		s.quiet = false
		m.registerChat(s)
		return s
	}
	a, b := chat("a", dir, false), chat("b", dir, false)
	tree := chat("w", dir+".covey/w", false) // a worktree Covey made for a chat of the project
	quick, other := chat("q", filepath.Join(dir, "tmp"), true), chat("o", t.TempDir(), false)

	code, l, body := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[
		{"title":"Show the full  question\n text","detail":"only one word shows"},{"title":"Fix update prompt","status":"in_progress"}]}`, "")
	if code != http.StatusOK || len(l.Items) != 2 || l.Items[0].ID != 1 || l.Items[0].Title != "Show the full question text" ||
		l.Items[0].Status != TrackPending || l.Items[1].Status != TrackInProgress || l.Items[0].ChatTitle != "Chat a" {
		t.Fatalf("add: %d %s", code, body)
	}
	for _, s := range []*Session{a, b, tree} {
		if c := s.Info().Requests; c == nil || c.Open != 2 || c.InProgress != 1 || c.Total != 2 {
			t.Fatalf("chat %s counts %+v", s.Info().ID, c)
		}
	}
	for _, s := range []*Session{quick, other} {
		if c := s.Info().Requests; c != nil {
			t.Fatalf("chat %s of another folder counts %+v", s.Info().ID, c)
		}
	}
	// Adding an open request again changes nothing but what is given.
	if _, l, _ = requestsCall(t, m, "POST", "/sessions/b/requests", `{"agent":true,"items":[{"title":"fix update prompt","note":"no release on GitHub"}]}`, ""); len(l.Items) != 2 || l.Items[1].Note == "" || l.Items[1].Status != TrackInProgress {
		t.Fatalf("duplicate: %+v", l.Items)
	}
	// Agents cannot remove; a bad change leaves the list alone.
	for _, bad := range []string{`{"agent":true,"items":[{"id":1,"remove":true}]}`, `{"items":[{"id":9,"status":"done"}]}`, `{"items":[{"id":1,"status":"nearly"}]}`,
		`{"items":[{"id":1,"status":"done"},{"note":"no title"}]}`, `{"items":[]}`} {
		if code, _, _ := requestsCall(t, m, "POST", "/sessions/a/requests", bad, ""); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if _, l, _ = requestsCall(t, m, "GET", "/sessions/a/requests", "", ""); l.Items[0].Status != TrackPending {
		t.Fatalf("a refused change was half applied: %+v", l.Items)
	}
	// A paired phone showing the chat marks one done; a terminal agent here reads the folder's list.
	if code, l, _ = requestsCall(t, m, "POST", "/sessions/b/requests", `{"items":[{"id":1,"status":"done"}]}`, "phone"); code != http.StatusOK || l.Items[0].Status != TrackDone {
		t.Fatalf("from the phone: %d %+v", code, l.Items)
	}
	if code, _, _ = requestsCall(t, m, "GET", "/requests?dir="+dir, "", "phone"); code == http.StatusOK {
		t.Fatal("a paired device read a folder's list by path")
	}
	if code, l, _ = requestsCall(t, m, "GET", "/requests?dir="+dir, "", ""); code != http.StatusOK || len(l.Items) != 2 {
		t.Fatalf("by folder: %d %+v", code, l)
	}
	// The list outlives this process, and a removed number is not used again.
	back := NewManager(m.State, m.Launcher)
	if l := back.TrackedRequests(requestDirScope(dir)); len(l.Items) != 2 || l.Items[0].Status != TrackDone {
		t.Fatalf("after a restart: %+v", l)
	}
	_, l, _ = requestsCall(t, m, "POST", "/sessions/a/requests", `{"items":[{"id":2,"remove":true},{"title":"Third"}]}`, "")
	if len(l.Items) != 2 || l.Items[1].ID != 3 || a.Info().Requests.Open != 1 {
		t.Fatalf("after removing: %+v", l.Items)
	}
}

func TestChatListAttentionFollowsOutstandingRequests(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	addChats := func(m *Manager) {
		for _, info := range []Info{
			{ID: "a", Cwd: dir, Status: StatusSleeping},
			{ID: "b", Cwd: dir, Status: StatusSleeping, Interaction: ModeAttended},
			{ID: "question", Cwd: t.TempDir(), Status: StatusWaiting},
		} {
			m.registerChat(newSession(m, info))
		}
	}
	assertAttention := func(m *Manager, blocked string) {
		t.Helper()
		for _, info := range m.List() {
			want := info.ID == blocked || info.ID == "question"
			if info.NeedsAttention != want {
				t.Errorf("%s attention = %t, want %t", info.ID, info.NeedsAttention, want)
			}
		}
	}
	addChats(m)
	code, _, body := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"title":"Update dependencies"}]}`, "")
	if code != http.StatusOK {
		t.Fatal(body)
	}
	code, list, body := requestsCall(t, m, "POST", "/sessions/b/requests",
		`{"agent":true,"items":[{"id":1,"status":"blocked","note":"Update now?","options":["Now","Later"]}]}`, "")
	if code != http.StatusOK || len(list.Items) != 1 || list.Items[0].Status != TrackBlocked {
		t.Fatal(body)
	}
	assertAttention(m, "b")
	reopened := NewManager(m.State, m.Launcher)
	addChats(reopened)
	assertAttention(reopened, "b")
	code, _, body = requestsCall(t, reopened, "POST", "/sessions/b/requests", `{"items":[{"id":1,"status":"pending"}]}`, "")
	if code != http.StatusOK {
		t.Fatal(body)
	}
	assertAttention(reopened, "")
}

func TestAgentsAreRemindedOfRequests(t *testing.T) {
	m, _ := newTestManager(t)
	on := false
	m.OperatorNotes = func() bool { return on }
	s := newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusSleeping})
	m.registerChat(s)
	if n := m.requestNote(s, "hello"); n != "" {
		t.Fatalf("note without the Hub: %q", n)
	}
	on = true
	if n := m.requestNote(s, "/compact"); n != "" {
		t.Fatalf("note on a slash command: %q", n)
	}
	if n := m.requestNote(s, "fix the login"); !strings.Contains(n, "`requests`") || strings.Contains(n, "Still open") || !strings.HasPrefix(n, "\n\n(Covey: ") {
		t.Fatalf("first note %q", n)
	}
	str := func(v string) *string { return &v }
	scope := requestScope(s.Info())
	info := s.Info()
	if _, err := m.ChangeRequests(scope, &info, []RequestChange{{Title: str("Fix the login"), Detail: str("On the phone only"), Status: str(TrackDone), Note: str("Token refresh")},
		{Title: str("Add dark mode")}}, false); err != nil {
		t.Fatal(err)
	}
	if n := m.requestNote(s, "ok"); strings.Contains(n, "dark mode") || !strings.Contains(n, "1 open") || !strings.Contains(n, "answer directly in chat, not action=answer") || len(n) > 300 {
		t.Fatalf("the agent knows its own list: %q", n)
	}
	// When the chat is actively working (or has an in_progress request), remind the agent to use action=answer for plain questions.
	s.setStatus(StatusWorking, "Working")
	if n := m.requestNote(s, "quick question"); !strings.Contains(n, "plain question while busy with other work: use action=answer") || len(n) > 300 {
		t.Fatalf("busy chat reminder: %q", n)
	}
	s.setStatus(StatusSleeping, "")
	if _, err := m.ChangeRequests(scope, &info, []RequestChange{{ID: 2, Status: str(TrackInProgress)}}, false); err != nil {
		t.Fatal(err)
	}
	if n := m.requestNote(s, "another question"); !strings.Contains(n, "plain question while busy with other work: use action=answer") || len(n) > 300 {
		t.Fatalf("in_progress reminder: %q", n)
	}
	if _, err := m.ChangeRequests(scope, &info, []RequestChange{{ID: 2, Status: str(TrackPending)}}, false); err != nil {
		t.Fatal(err)
	}
	// Mentioning a finished one brings back what was known about it.
	n := m.requestNote(s, `Request #1 is still broken, see also request #1 and request #77`)
	if strings.Count(n, "Fix the login") != 1 || !strings.Contains(n, "On the phone only") || !strings.Contains(n, "Token refresh") || !strings.Contains(n, "in_progress") {
		t.Fatalf("mention: %q", n)
	}
	// After a compaction, or a change by the owner, the open ones are listed again.
	for name, forget := range map[string]func(){
		"compaction": s.forgetRequestsTold,
		"owner":      func() { _, _ = m.ChangeRequests(scope, nil, []RequestChange{{ID: 2, Note: str("soon")}}, true) },
	} {
		forget()
		if n := m.requestNote(s, "go on"); !strings.Contains(n, "#2 Add dark mode [pending]") || strings.Contains(n, "#1 ") {
			t.Fatalf("after %s: %q", name, n)
		}
	}
}

func TestMessageDuringATurnCarriesTheRequestNote(t *testing.T) {
	m, s, d, in := queueTestChat(t)
	m.State, m.OperatorNotes = t.TempDir(), func() bool { return true }
	id := "u-1"
	s.upsert(Item{ID: id, Kind: KindUser, Text: "also fix the logs"})
	m.sendLive(s, queuedMsg{text: "also fix the logs", item: id}, false)
	feedClaude(t, d, `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls"}}]}}`)
	if got := in.String(); !strings.Contains(got, "also fix the logs") || !strings.Contains(got, "`requests`") {
		t.Fatalf("Claude got %q", got)
	}
	if it, _ := s.item(id); it.Text != "also fix the logs" {
		t.Fatalf("the owner sees Covey's note: %q", it.Text)
	}
	// Claude Code echoes the message with the note; it still counts as read.
	echo, _ := json.Marshal(map[string]any{"type": "user", "isReplay": true, "message": map[string]any{"role": "user", "content": d.pend[0].prompt()}})
	feedClaude(t, d, string(echo))
	if len(d.pend) != 0 {
		t.Fatal("the echoed message still waits")
	}
}

func TestBlockedRequestsOfferAnswers(t *testing.T) {
	m, _ := newTestManager(t)
	m.registerChat(newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusSleeping, Interaction: ModeAttended}))
	_, l, body := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"title":"Build the APK","status":"blocked",
		"note":"May I push to Forgejo?","options":["Yes, push  it","Yes, push it","","Not now","3","4","5"]}]}`, "")
	if got := strings.Join(l.Items[0].Options, "|"); got != "Yes, push it|Not now|3|4" {
		t.Fatalf("options %q in %s", got, body)
	}
	// An agent can take the answers back.
	if _, l, _ = requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"id":1,"note":"Which branch?","options":[]}]}`, ""); len(l.Items[0].Options) != 0 {
		t.Fatalf("old answers stayed: %+v", l.Items)
	}
	_, _, _ = requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"id":1,"options":["main","dev"]}]}`, "")
	// Answered from the panel: no longer blocked, nothing left to tap.
	if _, l, _ = requestsCall(t, m, "POST", "/sessions/a/requests", `{"items":[{"id":1,"status":"pending","note":"Which branch?\nAnswer: main"}]}`, "phone"); len(l.Items[0].Options) != 0 || l.Items[0].Status != TrackPending {
		t.Fatalf("answered: %+v", l.Items)
	}
}

func TestBlockedRequestAlertsOwnerAndAnswersFromNotification(t *testing.T) {
	m, _ := newTestManager(t)
	var alerted []Attention
	var resolved []Info
	m.OnAttention = func(a Attention) { alerted = append(alerted, a) }
	m.OnLocalResolved = func(i Info) { resolved = append(resolved, i) }

	dir := t.TempDir()
	s := newSession(m, Info{ID: "chat1", Provider: "claude", ProviderName: "Claude Code", Title: "Deploy check", Cwd: dir, Status: StatusWorking, Interaction: ModeAttended})
	m.registerChat(s)

	// Marking a request blocked as the agent immediately fires OnAttention with question + choice buttons.
	code, _, body := requestsCall(t, m, "POST", "/sessions/chat1/requests",
		`{"agent":true,"items":[{"title":"Deploy to dubai","status":"blocked","note":"May I deploy covey-core to dubai now?","options":["Yes, deploy","Not now"]}]}`, "")
	if code != http.StatusOK {
		t.Fatalf("save blocked: %d %s", code, body)
	}
	if len(alerted) != 1 {
		t.Fatalf("expected 1 blocked alert, got %d", len(alerted))
	}
	a := alerted[0]
	if !a.Waiting || a.Request != RequestQuestion || a.RequestID != "tracked-1" || a.Body != "May I deploy covey-core to dubai now?" {
		t.Fatalf("unexpected alert: %+v", a)
	}
	if opts := AlertOptions(a.Choices, a.Questions); strings.Join(opts, "|") != "Yes, deploy|Not now" {
		t.Fatalf("alert buttons = %v", opts)
	}

	// Re-saving the exact same blocked request without changing note/options does not spam another alert.
	requestsCall(t, m, "POST", "/sessions/chat1/requests",
		`{"agent":true,"items":[{"id":1,"status":"blocked","note":"May I deploy covey-core to dubai now?","options":["Yes, deploy","Not now"]}]}`, "")
	if len(alerted) != 1 {
		t.Fatalf("duplicate alert fired: %d", len(alerted))
	}

	// Finishing the turn cleanly while that blocked request is still active does NOT dismiss
	// or overwrite the question notification with a generic "Finished" alert.
	m.turnEnded(s, "", false)
	if len(alerted) != 1 || len(resolved) != 0 {
		t.Fatalf("turnEnded disturbed blocked-request alert: alerted=%d resolved=%d", len(alerted), len(resolved))
	}

	// Changing the blocking question re-alerts the owner.
	requestsCall(t, m, "POST", "/sessions/chat1/requests",
		`{"agent":true,"items":[{"id":1,"status":"blocked","note":"Also install 0.3.18 on phones?","options":["Yes, both","Dubai only"]}]}`, "")
	if len(alerted) != 2 || alerted[1].Body != "Also install 0.3.18 on phones?" {
		t.Fatalf("updated question did not re-alert: %+v", alerted)
	}

	// Answering directly from the notification button moves the request back to pending,
	// clears the notification, and queues the answer message into the chat.
	if err := m.AlertAnswer(AlertAgent("chat1", "tracked-1"), "2", ""); err != nil {
		t.Fatalf("AlertAnswer: %v", err)
	}
	list := m.TrackedRequests(requestScope(s.Info()))
	if len(list.Items) != 1 || list.Items[0].Status != TrackPending || !strings.HasPrefix(list.Items[0].Note, "Answer: Dubai only") {
		t.Fatalf("after AlertAnswer: %+v", list.Items)
	}
	if len(resolved) == 0 {
		t.Fatalf("expected notification to be cleared on answer")
	}
	var gotUserMsg string
	s.mu.Lock()
	for _, it := range s.items {
		if it.Kind == KindUser {
			gotUserMsg = it.Text
		}
	}
	s.mu.Unlock()
	if !strings.Contains(gotUserMsg, "About request #1 (Deploy to dubai): Dubai only") {
		t.Fatalf("chat did not receive formatted answer message: %q", gotUserMsg)
	}

	// Owner unblocking a request from the panel also clears the alert cleanly.
	requestsCall(t, m, "POST", "/sessions/chat1/requests",
		`{"agent":true,"items":[{"id":1,"status":"blocked","note":"Ready?"}]}`, "")
	beforeResolved := len(resolved)
	requestsCall(t, m, "POST", "/sessions/chat1/requests",
		`{"items":[{"id":1,"status":"pending","note":"Answer: Ready"}]}`, "")
	if len(resolved) <= beforeResolved {
		t.Fatalf("owner unblocking in panel did not clear alert")
	}
}

func TestFeedbackMentionExpandsInChatNote(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return true }
	s := newSession(m, Info{ID: "c1", Provider: "claude", Cwd: t.TempDir(), Status: StatusSleeping})
	m.registerChat(s)
	// Seed a legacy feedback item without an ID to verify migration + mention expansion.
	legacy := `[{"kind":"bug","title":"Composer loses focus","detail":"Focus jumps while typing","project":"covey","created":1700000000000}]`
	fbPath := filepath.Join(m.State, "agentchat", "feedback.json")
	if err := os.MkdirAll(filepath.Dir(fbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fbPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	note := m.requestNote(s, "Please fix feedback #1 (Composer loses focus)")
	if !strings.Contains(note, `Feedback #1 (bug, from covey, open): "Composer loses focus".`) ||
		!strings.Contains(note, "Focus jumps while typing") ||
		!strings.Contains(note, `covey_feedback (action="done", id=1`) {
		t.Fatalf("feedback mention missing from note: %q", note)
	}
	done := true
	res := "Fixed in 0.3.22"
	list, err := m.UpdateFeedback(1, FeedbackUpdate{Done: &done, Resolution: &res})
	if err != nil || len(list.Reports) != 1 || !list.Reports[0].Done || list.Reports[0].Resolution != res {
		t.Fatalf("UpdateFeedback done: %+v, %v", list, err)
	}
	note2 := m.requestNote(s, "Check feedback #1")
	if !strings.Contains(note2, "done") || !strings.Contains(note2, res) {
		t.Fatalf("done feedback mention missing resolution: %q", note2)
	}
}

func TestPanelAnswerDoesNotClearOtherBlockedRequest(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return true }
	dir := t.TempDir()
	s := newSession(m, Info{ID: "c1", Provider: "fake-acp", Cwd: dir, Status: StatusIdle})
	m.registerChat(s)

	// Block two requests in one save (#1 deploy approval, #2 phone number).
	requestsCall(t, m, "POST", "/sessions/c1/requests",
		`{"agent":true,"items":[{"title":"Deploy site","status":"blocked","note":"May I deploy and commit?","options":["Yes, deploy","Hold"]},{"title":"Pick phone number","status":"blocked","note":"Which phone number for the button?","options":["Ending 1234","Ending 5678"]}]}`, "")

	// Simulate Requests panel answering ONLY #2: first marks #2 pending, then sends chat prompt.
	requestsCall(t, m, "POST", "/sessions/c1/requests",
		`{"items":[{"id":2,"status":"pending","note":"Answer: Ending 1234\nWhich phone number for the button?"}]}`, "")
	m.answerBlockedFromPrompt(s, "About request #2 (Pick phone number): Ending 1234")

	list := m.TrackedRequests(requestScope(s.Info()))
	if len(list.Items) != 2 {
		t.Fatalf("expected 2 items, got %+v", list.Items)
	}
	if list.Items[0].Status != TrackBlocked || list.Items[0].Note != "May I deploy and commit?" || len(list.Items[0].Options) != 2 {
		t.Fatalf("answering #2 corrupted #1: %+v", list.Items[0])
	}
	if list.Items[1].Status != TrackPending || !strings.HasPrefix(list.Items[1].Note, "Answer: Ending 1234") {
		t.Fatalf("#2 should be pending with answer: %+v", list.Items[1])
	}

	// Late panel answer arriving after agent already set #1 to in_progress keeps it in_progress.
	requestsCall(t, m, "POST", "/sessions/c1/requests",
		`{"agent":true,"items":[{"id":1,"status":"in_progress","note":"Deploying now"}]}`, "")
	requestsCall(t, m, "POST", "/sessions/c1/requests",
		`{"items":[{"id":1,"status":"pending","note":"Answer: Yes, deploy\nMay I deploy and commit?"}]}`, "")
	list = m.TrackedRequests(requestScope(s.Info()))
	if list.Items[0].Status != TrackInProgress {
		t.Fatalf("late panel answer regressed in_progress to %q: %+v", list.Items[0].Status, list.Items[0])
	}
	note := m.requestNote(s, "About request #1 (Deploy site): Yes, deploy")
	if !strings.Contains(note, "now in_progress") {
		t.Fatalf("requestNote should report now in_progress, got: %q", note)
	}
}
