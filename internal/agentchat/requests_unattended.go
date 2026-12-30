// Unattended chats do not wait on the Requests panel: a request the agent marks blocked is answered at once with its recommended option, like ask_user, and the chat is told to go on.
package agentchat

import (
	"fmt"
	"slices"
	"strings"
)

// autoAnswersMax is how many questions about one request Covey answers for an unattended
// owner; after that it waits for them, so a step only the owner can do cannot loop.
const autoAnswersMax = 3

type answeredRequest struct {
	asked  TrackedRequest // as the agent sent it
	answer string
	stamp  string // who and when (answerStamp)
}

// answerUnattended answers the newly blocked requests in l: each goes back to pending with the
// recommended option (or the first) as its answer. A question Covey already answered, and one
// past autoAnswersMax, stays blocked and is returned in waiting. One that needs the owner's
// permission is in both: it waits for them while the chat goes on without it.
func (l *RequestList) answerUnattended(blocked []TrackedRequest) (done []answeredRequest, waiting []TrackedRequest) {
	for _, b := range blocked {
		at := slices.IndexFunc(l.Items, func(r TrackedRequest) bool { return r.ID == b.ID })
		asked := strings.ToLower(strings.TrimSpace(b.Note))
		if at < 0 || len(b.AutoAsked) >= autoAnswersMax || slices.Contains(b.AutoAsked, asked) {
			waiting = append(waiting, b)
			continue
		}
		q := Question{ID: "q", Header: b.Title, Question: b.Note}
		for _, o := range b.Options {
			q.Options = append(q.Options, QOption{Label: o})
		}
		answer := defaultAnswer(Request{Questions: []Question{q}}, ModeUnattended, 0).Answers["q"][0]
		r := &l.Items[at]
		r.AutoAsked = append(slices.Clone(b.AutoAsked), asked)
		r.recordAnswer(answer, AnsweredByAuto, "", nowMS())
		done = append(done, answeredRequest{b, answer, r.answerStamp()})
		if strings.HasPrefix(answer, notApproved) {
			waiting = append(waiting, *r)
			continue
		}
		r.Status, r.Options = TrackPending, nil
		r.Note = clipN(strings.TrimSpace(trackedAnswerNote(b.Note, answer)), trackedTextMax)
	}
	return done, waiting
}

// tellAnswered gives the chat its answers in one message, so an agent that ended its turn to
// wait for the owner goes on. If the message cannot be delivered the requests are blocked again,
// which alerts the owner because those questions count as answered.
//
// An answer the owner has overtaken meanwhile is not sent.
func (m *Manager) tellAnswered(scope string, chat Info, answered []answeredRequest) {
	now := m.TrackedRequests(scope).Items
	answered = slices.DeleteFunc(answered, func(a answeredRequest) bool {
		return slices.ContainsFunc(now, func(r TrackedRequest) bool {
			return r.ID == a.asked.ID && r.AnsweredBy == AnsweredByOwner
		})
	})
	if len(answered) == 0 {
		return
	}
	var b strings.Builder
	for _, a := range answered {
		fmt.Fprintf(&b, "About %s: %s %s\n", trackedRequestMention(a.asked), a.stamp, a.answer)
	}
	b.WriteString("\nCovey answered because this chat is unattended; the owner has not. Go on with the work. " +
		"A request that was not approved stays open for the owner, whose answer comes as a message marked [owner, …] and replaces this one. " +
		"If only the owner can do a step, set that request to blocked again and work on something else.")
	if err := m.Prompt(chat.ID, b.String()); err == nil {
		return
	}
	var back []RequestChange
	blocked := TrackBlocked
	for _, a := range answered {
		note, options := a.asked.Note, slices.Clone(a.asked.Options)
		back = append(back, RequestChange{ID: a.asked.ID, Status: &blocked, Note: &note, Options: &options})
	}
	_, _ = m.ChangeRequests(scope, &chat, back, false)
}
