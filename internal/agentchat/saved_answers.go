// Saved answers: what an agent answered to the owner's plain questions, kept beside the project's tracked requests (same list, revision and file) so an answer does not get lost in a long chat. The owner reads them under Requests and mentions one again as "answer #N".
package agentchat

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxSavedAnswers  = 100 // older ones leave the list
	savedQuestionMax = 200
	savedAnswerMax   = 16000 // bytes
	// savedPreview is how much of an answer the list carries; the panel reads the rest when one
	// is opened, so a status change does not send every answer again.
	savedPreview = 240
	savedInNote  = 3000 // bytes of a mentioned answer in the agent's copy of a message
)

// SavedAnswer is one question of the owner with the agent's answer in Markdown.
type SavedAnswer struct {
	ID       int    `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// More says Answer is only its beginning.
	More      bool   `json:"more,omitempty"`
	Chat      string `json:"chat,omitempty"`
	ChatTitle string `json:"chat_title,omitempty"`
	Created   int64  `json:"created"` // Unix ms
	Updated   int64  `json:"updated"`
}

// AnswerChange saves an answer (no ID, or a question that is saved already), changes the one
// with ID, or removes it.
type AnswerChange struct {
	ID       int    `json:"id,omitempty"`
	Question string `json:"question,omitempty"`
	Answer   string `json:"answer,omitempty"`
	// Remove deletes the answer; only the owner can.
	Remove bool `json:"remove,omitempty"`
}

// SavedAnswerReply is the list after a change, with the answer it saved.
type SavedAnswerReply struct {
	RequestList
	Saved *SavedAnswer `json:"saved,omitempty"`
}

// cutText shortens s to at most n bytes without splitting a character.
func cutText(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimRight(s[:n], " \n") + "…", true
}

// brief is the list as clients get it: every answer only with its beginning.
func (l RequestList) brief() RequestList {
	l.Answers = slices.Clone(l.Answers)
	for i := range l.Answers {
		a := &l.Answers[i]
		a.Answer, a.More = cutText(a.Answer, savedPreview)
	}
	return l
}

func (l *RequestList) applyAnswer(chat *Info, c AnswerChange, owner bool) (*SavedAnswer, error) {
	question, _ := cutText(strings.Join(strings.Fields(c.Question), " "), savedQuestionMax)
	answer := strings.TrimSpace(c.Answer)
	at := -1
	if c.ID != 0 {
		if at = slices.IndexFunc(l.Answers, func(a SavedAnswer) bool { return a.ID == c.ID }); at < 0 {
			return nil, fmt.Errorf("%w: there is no answer #%d", ErrBadRequest, c.ID)
		}
	}
	if c.Remove {
		if !owner || at < 0 {
			return nil, fmt.Errorf("%w: only the owner removes an answer", ErrBadRequest)
		}
		l.Answers = slices.Delete(l.Answers, at, at+1)
		return nil, nil
	}
	if len(answer) > savedAnswerMax {
		return nil, fmt.Errorf("%w: an answer has at most %d bytes; shorten it or put the rest in a file it names", ErrBadRequest, savedAnswerMax)
	}
	if answer == "" || at < 0 && question == "" {
		return nil, fmt.Errorf("%w: give the question and its answer", ErrBadRequest)
	}
	if at < 0 { // the same question asked again gets the newer answer
		at = slices.IndexFunc(l.Answers, func(a SavedAnswer) bool { return strings.EqualFold(a.Question, question) })
	}
	now := nowMS()
	if at < 0 {
		l.NextAnswer = max(l.NextAnswer, 1)
		l.Answers = append(l.Answers, SavedAnswer{ID: l.NextAnswer, Created: now})
		l.NextAnswer++
		if extra := len(l.Answers) - maxSavedAnswers; extra > 0 {
			l.Answers = slices.Delete(l.Answers, 0, extra)
		}
		at = len(l.Answers) - 1
	}
	a := &l.Answers[at]
	if question != "" {
		a.Question = question
	}
	if chat != nil {
		a.Chat, a.ChatTitle = chat.ID, chat.Title
	}
	a.Answer, a.Updated = answer, now
	saved := *a
	return &saved, nil
}

// ChangeAnswers saves, changes or removes one answer in scope and shows the list in every chat
// of the project.
func (m *Manager) ChangeAnswers(scope string, chat *Info, c AnswerChange, owner bool) (SavedAnswerReply, error) {
	m.reqMu.Lock()
	next := *m.requestsLocked(scope)
	next.Answers = slices.Clone(next.Answers)
	saved, err := next.applyAnswer(chat, c, owner)
	if err == nil {
		err = m.storeRequestsLocked(scope, &next)
	}
	m.reqMu.Unlock()
	if err != nil {
		return SavedAnswerReply{}, err
	}
	m.showRequestCounts(scope, &next)
	return SavedAnswerReply{RequestList: m.TrackedRequests(scope).brief(), Saved: saved}, nil
}

// SavedAnswer returns one answer in full.
func (m *Manager) SavedAnswer(scope string, id int) (SavedAnswer, error) {
	for _, a := range m.TrackedRequests(scope).Answers {
		if a.ID == id {
			return a, nil
		}
	}
	return SavedAnswer{}, fmt.Errorf("%w: there is no answer #%d", ErrBadRequest, id)
}

// mentionedAnswer finds "answer #3" in a message.
var mentionedAnswer = regexp.MustCompile(`(?i)\banswer\s+#(\d{1,6})\b`)

// answerNote gives the agent the saved answers a message mentions.
func answerNote(list RequestList, text string) string {
	var b strings.Builder
	seen := map[int]bool{}
	for _, hit := range mentionedAnswer.FindAllStringSubmatch(text, 4) {
		id, _ := strconv.Atoi(hit[1])
		at := slices.IndexFunc(list.Answers, func(a SavedAnswer) bool { return a.ID == id })
		if at < 0 || seen[id] {
			continue
		}
		seen[id] = true
		a := list.Answers[at]
		said, cut := cutText(a.Answer, savedInNote)
		fmt.Fprintf(&b, " Answer #%d, saved %s, is an agent's answer to the owner's question %q: <answer>%s</answer>", a.ID,
			time.UnixMilli(a.Updated).UTC().Format("2006-01-02T15:04Z"), a.Question, said)
		if cut {
			fmt.Fprintf(&b, " (the rest: `requests` action=answer id=%d)", a.ID)
		}
		b.WriteString(" If it changes, save it again with that id.")
	}
	return b.String()
}

// answerRoutes serves the answers of a chat's project, and by folder for an agent CLI in a
// terminal (dir names the scope or has replied with an error).
func (m *Manager) answerRoutes(mux *http.ServeMux, dir func(http.ResponseWriter, *http.Request) (string, bool)) {
	read := func(w http.ResponseWriter, r *http.Request, scope string) {
		id, _ := strconv.Atoi(r.PathValue("answer"))
		a, err := m.SavedAnswer(scope, id)
		reply(w, a, err)
	}
	change := func(w http.ResponseWriter, r *http.Request, scope string, chat *Info) {
		var req struct {
			AnswerChange
			// Agent marks a change by the chat's agent (the Covey MCP); others are the owner's.
			Agent bool `json:"agent"`
		}
		if decode(w, r, &req) {
			res, err := m.ChangeAnswers(scope, chat, req.AnswerChange, !req.Agent)
			reply(w, res, err)
		}
	}
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/answers/{answer}", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		read(w, r, requestScope(s.Info()))
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/answers", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		info := s.Info()
		change(w, r, requestScope(info), &info)
	})
	mux.HandleFunc("GET "+Prefix+"/answers/{answer}", func(w http.ResponseWriter, r *http.Request) {
		if scope, ok := dir(w, r); ok {
			read(w, r, scope)
		}
	})
	mux.HandleFunc("POST "+Prefix+"/answers", func(w http.ResponseWriter, r *http.Request) {
		if scope, ok := dir(w, r); ok {
			change(w, r, scope, nil)
		}
	})
}
