// Tests saved answers: shared by a project's chats with their own numbers, brief in lists and full when read, the owner's removal, what an agent gets with a mention, and that they survive a restart.
package agentchat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSavedAnswers(t *testing.T) {
	m, _ := newTestManager(t)
	m.OperatorNotes = func() bool { return true }
	dir := t.TempDir()
	chat := func(id string) *Session {
		s := newSession(m, Info{ID: id, Provider: "claude", Title: "Chat " + id, Cwd: dir, Status: StatusSleeping})
		s.quiet = false
		m.registerChat(s)
		return s
	}
	a, b := chat("a"), chat("b")
	call := func(method, path, body, peer string) (int, SavedAnswerReply, SavedAnswer) {
		t.Helper()
		r := httptest.NewRequest(method, Prefix+path, strings.NewReader(body))
		if peer != "" {
			r.Header.Set(PeerHeader, peer)
		}
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, r)
		var list SavedAnswerReply
		var one SavedAnswer
		_, _ = json.Unmarshal(w.Body.Bytes(), &list), json.Unmarshal(w.Body.Bytes(), &one)
		return w.Code, list, one
	}
	long := "**No.** " + strings.Repeat("Größe ", 1000)
	body, _ := json.Marshal(map[string]any{"agent": true, "question": " Must it be\n rebuilt? ", "answer": long})
	code, l, _ := call("POST", "/sessions/a/answers", string(body), "")
	if code != http.StatusOK || l.Saved == nil || l.Saved.ID != 1 || l.Saved.Question != "Must it be rebuilt?" || l.Saved.ChatTitle != "Chat a" {
		t.Fatalf("save: %d %+v", code, l)
	}
	if got := l.Answers[0]; !got.More || len(got.Answer) > savedPreview+4 || !utf8.ValidString(got.Answer) {
		t.Fatalf("the list carries the whole answer: %+v", got)
	}
	// Every chat of the project counts it, though nothing was requested.
	for _, s := range []*Session{a, b} {
		if c := s.Info().Requests; c == nil || c.Answers != 1 || c.Total != 0 || c.Open != 0 {
			t.Fatalf("counts %+v", c)
		}
	}
	if code, _, one := call("GET", "/sessions/b/answers/1", "", "phone"); code != http.StatusOK || one.Answer != strings.TrimSpace(long) || one.More {
		t.Fatalf("full answer from a phone: %d, %d bytes", code, len(one.Answer))
	}
	// The same question again replaces the answer; another one gets the next number.
	_, _, _ = call("POST", "/sessions/b/answers", `{"agent":true,"question":"must it be rebuilt?","answer":"Only the add-on."}`, "")
	if _, l, _ = call("POST", "/answers?dir="+dir, `{"agent":true,"question":"And data?","answer":"It stays."}`, ""); len(l.Answers) != 2 || l.Saved.ID != 2 || l.Answers[0].Answer != "Only the add-on." {
		t.Fatalf("again: %+v", l.Answers)
	}
	for _, bad := range []string{`{"agent":true,"id":1,"remove":true}`, `{"agent":true,"question":"x"}`, `{"agent":true,"answer":"x"}`, `{"id":9,"answer":"x"}`,
		fmt.Sprintf(`{"question":"x","answer":%q}`, strings.Repeat("x", savedAnswerMax+1))} {
		if code, _, _ := call("POST", "/sessions/a/answers", bad, ""); code != http.StatusBadRequest {
			t.Errorf("%.60s: %d", bad, code)
		}
	}
	if code, _, _ := call("GET", "/answers/1?dir="+dir, "", "phone"); code == http.StatusOK {
		t.Fatal("a paired device read a folder's answer by path")
	}
	// A mention brings the question and its answer, once.
	n := m.requestNote(a, "answer #1 is wrong, see Answer #1 and answer #7")
	if strings.Count(n, "Only the add-on.") != 1 || !strings.Contains(n, "must it be rebuilt?") || strings.Contains(n, "#7") {
		t.Fatalf("mention: %q", n)
	}
	// Changing a request keeps the answers, and they outlive this process.
	if _, l, _ := requestsCall(t, m, "POST", "/sessions/a/requests", `{"agent":true,"items":[{"title":"Fix it"}]}`, ""); len(l.Answers) != 2 {
		t.Fatalf("a request dropped the answers: %+v", l)
	}
	if l := NewManager(m.State, m.Launcher).TrackedRequests(requestDirScope(dir)); len(l.Answers) != 2 || len(l.Items) != 1 {
		t.Fatalf("after a restart: %+v", l)
	}
	if _, l, _ = call("POST", "/sessions/a/answers", `{"id":2,"remove":true}`, "phone"); len(l.Answers) != 1 || a.Info().Requests.Answers != 1 {
		t.Fatalf("removed: %+v", l.Answers)
	}
	if _, l, _ = call("POST", "/sessions/a/answers", `{"question":"Third?","answer":"Yes"}`, ""); l.Saved.ID != 3 {
		t.Fatalf("a removed number is used again: %+v", l.Saved)
	}
}

func TestMentioningAnAnswerLeavesABlockedRequest(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "a", Provider: "claude", Cwd: t.TempDir(), Status: StatusSleeping})
	m.registerChat(s)
	info, title, blocked, note := s.Info(), "Publish it", TrackBlocked, "May I publish it?"
	scope := requestScope(info)
	if _, err := m.ChangeRequests(scope, &info, []RequestChange{{Title: &title, Status: &blocked, Note: &note}}, false); err != nil {
		t.Fatal(err)
	}
	m.answerBlockedFromPrompt(s, "answer #1 (Must it be rebuilt?) is not right")
	if r := m.TrackedRequests(scope).Items[0]; r.Status != TrackBlocked {
		t.Fatalf("a message about a saved answer answered the question: %+v", r)
	}
	m.answerBlockedFromPrompt(s, "yes")
	if r := m.TrackedRequests(scope).Items[0]; r.Status != TrackPending {
		t.Fatalf("a direct reply no longer answers it: %+v", r)
	}
}
