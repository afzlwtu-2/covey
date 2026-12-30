// Questions an agent asks the owner through Covey (the Covey MCP's ask_user): a question item in the chat that the owner answers there or from the notification's buttons on any device, answered by Covey itself in unattended mode or after the attended wait.
package agentchat

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// askPrefix marks request items Covey raised for an agent's question (no driver answers them).
const askPrefix = "ask-"

// AskRequest is one question for the owner.
type AskRequest struct {
	Question string    `json:"question"`
	Header   string    `json:"header,omitempty"`
	Options  []QOption `json:"options,omitempty"`
	Multi    bool      `json:"multi,omitempty"`
	// TrackedRequestID links this question to an existing blocked request in this list.
	TrackedRequestID int `json:"tracked_request_id,omitempty"`
	// Wait is how long the call waits for the answer (seconds, 0 to 55; default 45). A
	// question still open after that is "pending" and AskResult keeps waiting.
	Wait int `json:"wait,omitempty"`
}

// AskResult is where a question stands.
type AskResult struct {
	Request string `json:"request"`
	State   string `json:"state"` // pending, answered, dismissed, cancelled
	Answer  string `json:"answer,omitempty"`
	// Message is what the owner wrote in the chat around a question they closed without an
	// answer; the agent also gets it as a normal message.
	Message string `json:"message,omitempty"`
	// By is who answered: the owner, or Covey for an unattended or timed-out owner.
	By   string `json:"by,omitempty"`
	Mode string `json:"mode"` // the chat's interaction mode when asked
	Hint string `json:"hint,omitempty"`
}

const askMaxWait = 55 * time.Second

// stateDismissed is a question the owner closed without an answer (the card's Dismiss). It is
// kept apart from "answered", which an agent could take as consent.
const stateDismissed = "dismissed"

// answeredState is the state a request gets from the owner's reply.
func answeredState(r Request, answer string) string {
	if r.Kind == RequestQuestion && strings.TrimSpace(answer) == "" {
		return stateDismissed
	}
	return "answered"
}

// messageSince returns the owner's newest message sent at or after at (Unix ms), or one the
// agent has not read yet.
func (s *Session) messageSince(at int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.items) - 1; i >= 0; i-- {
		if it := s.items[i]; it.Kind == KindUser && (it.Queued || it.Time >= at) {
			return clipN(it.Text, 2000)
		}
	}
	return ""
}

func askWait(sec int) time.Duration {
	if sec <= 0 {
		return 45 * time.Second
	}
	return min(time.Duration(sec)*time.Second, askMaxWait)
}

// AskOwner puts the agent's question in chat id and waits up to req.Wait for the answer.
func (m *Manager) AskOwner(ctx context.Context, id string, req AskRequest) (AskResult, error) {
	s, err := m.Get(id)
	if err != nil {
		return AskResult{}, err
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" || len(req.Question) > 4000 || len(req.Options) > 12 {
		return AskResult{}, fmt.Errorf("%w: a question (up to 4000 characters) and at most 12 options", ErrBadRequest)
	}
	tracked, err := m.trackedQuestion(s.Info(), req.Question, req.TrackedRequestID)
	if err != nil {
		return AskResult{}, err
	}
	opts := make([]QOption, 0, len(req.Options))
	for _, o := range req.Options {
		if l := strings.TrimSpace(o.Label); l != "" {
			opts = append(opts, QOption{Label: clipN(l, 200), Description: clipN(strings.TrimSpace(o.Description), 400)})
		}
	}
	title := firstNonEmpty(strings.TrimSpace(req.Header), "The agent asks")
	it := Item{ID: askPrefix + newID(), Time: nowMS(), Request: &Request{Kind: RequestQuestion, Title: clipN(title, 120), tracked: tracked,
		Questions: []Question{{ID: "q1", Header: clipN(strings.TrimSpace(req.Header), 60), Question: req.Question, Options: opts, Multi: req.Multi, Other: true}}}}
	m.openRequest(s, it)
	return m.AskResult(ctx, id, it.ID, req.Wait)
}

// AskResult waits up to wait seconds for the answer to question req in chat id.
func (m *Manager) AskResult(ctx context.Context, id, req string, wait int) (AskResult, error) {
	s, err := m.Get(id)
	if err != nil {
		return AskResult{}, err
	}
	if !strings.HasPrefix(req, askPrefix) {
		return AskResult{}, fmt.Errorf("%w: not a question asked through Covey", ErrBadRequest)
	}
	deadline := time.Now().Add(askWait(wait))
	for {
		it, ok := s.item(req)
		if !ok || it.Request == nil {
			return AskResult{}, fmt.Errorf("%w: no such question", ErrBadRequest)
		}
		res := AskResult{Request: req, State: it.Request.State, Mode: m.interaction(s.Info())}
		switch it.Request.State {
		case stateDismissed, "answered":
			res.Answer, res.By = it.Request.Answer, "owner"
			if strings.TrimSpace(res.Answer) == "" { // older journals saved a dismissal as answered
				res.State, res.Message = stateDismissed, s.messageSince(it.Time)
				res.Hint = "The owner closed the question without choosing or typing an answer. This is not consent and not a decision: do not do what needed their answer."
				if res.Message != "" {
					res.Hint += " They wrote `message` in the chat instead; follow that."
				}
				return res, nil
			}
			if strings.Contains(res.Answer, "(chosen by Covey") {
				res.By = "covey"
				res.Hint = "Covey chose for the owner; record this decision (DECISSIONS.md in a project)."
			}
			return res, nil
		case "open":
			if !time.Now().Before(deadline) || ctx.Err() != nil {
				res.State = "pending"
				res.Hint = "Still waiting for the owner. Call ask_result with this request to keep waiting while you do independent work, or end your turn and Covey will deliver the owner's late answer as a new message when they reply."
				return res, nil
			}
		default:
			res.Hint = "The question was closed without an answer (the turn stopped)."
			return res, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// answerAsk records the owner's (or Covey's) answer to a question Covey raised.
// When the agent's turn has already ended (idle or sleeping), an owner answer is also
// delivered as a new message so the chat resumes automatically.
func (m *Manager) answerAsk(s *Session, a Answer) error {
	s.askMu.Lock()
	current, ok := s.item(a.Request)
	if !ok || current.Request == nil || current.Request.State != "open" {
		s.askMu.Unlock()
		return fmt.Errorf("%w: already answered", ErrBadRequest)
	}
	answer := answerSummary(*current.Request, a)
	state := answeredState(*current.Request, answer)
	if !a.automatic {
		if err := m.clearTrackedQuestion(s, current.Request, answer); err != nil {
			s.askMu.Unlock()
			return err
		}
	}
	wasBusy := s.Info().busy() || s.Info().Status == StatusStarting
	question := ""
	if len(current.Request.Questions) > 0 {
		question = strings.TrimSpace(current.Request.Questions[0].Question)
	}
	s.modify(a.Request, func(it *Item) {
		it.Request.State = state
		it.Request.Answer = answer
	})
	m.resolved(s)
	if s.openRequests() == 0 {
		s.mu.Lock()
		waiting := s.info.Status == StatusWaiting
		s.mu.Unlock()
		if waiting {
			s.setStatus(StatusWorking, "Working")
		}
	}
	s.askMu.Unlock()
	if !wasBusy && !a.automatic && answer != "" {
		msg := "Answer: " + answer
		if question != "" {
			msg = fmt.Sprintf("Answer to %q: %s", clipN(question, 200), answer)
		}
		if err := m.prompt(s, msg, nil, false, false); err != nil {
			s.upsert(Item{
				ID:   "n-" + newID(),
				Kind: KindNotice,
				Text: "Your answer was saved, but the agent is idle and could not resume automatically. Send a message to continue.",
			})
		}
	}
	return nil
}

func (m *Manager) askRoutes(mux interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}) {
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/ask", func(w http.ResponseWriter, r *http.Request) {
		var req AskRequest
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		if !decode(w, r, &req) {
			return
		}
		res, err := m.AskOwner(r.Context(), r.PathValue("id"), req)
		reply(w, res, err)
	})
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/ask/{req}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		res, err := m.AskResult(r.Context(), r.PathValue("id"), r.PathValue("req"), wait)
		reply(w, res, err)
	})
}
