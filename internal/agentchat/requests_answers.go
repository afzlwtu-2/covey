// Who answered a tracked request and when: the owner or Covey for an unattended one, the stamp agents see in the message about it, automatic answers withdrawn once the owner has answered, and which requests the owner's panel has loaded.
package agentchat

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// TrackedRequest.AnsweredBy.
const (
	AnsweredByOwner = "owner"
	AnsweredByAuto  = "automatic"
)

// Where the owner answered (TrackedRequest.AnsweredFrom), as the stamp says it.
const (
	fromPanel        = "from the panel"
	fromNotification = "from the notification"
	fromChat         = "in the chat"
)

const (
	autoMark   = "[automatic, "
	answerLead = "Answer:"
)

func clockUTC(ms int64) string { return time.UnixMilli(ms).UTC().Format("15:04:05Z") }

// answerStamp is the fixed form of an answer's source and time.
func (r TrackedRequest) answerStamp() string {
	if r.AnsweredBy == AnsweredByAuto {
		return autoMark + clockUTC(r.AnsweredAt) + ", no owner answer]"
	}
	return "[owner, " + clockUTC(r.AnsweredAt) + ", " + firstNonEmpty(r.AnsweredFrom, fromPanel) + "]"
}

// answeredFrom reads the owner's answer out of the note that records it (trackedAnswerNote,
// also written by the app): what follows "Answer:" up to the question.
func answeredFrom(note, question string) (string, bool) {
	said, ok := strings.CutPrefix(strings.TrimSpace(note), answerLead)
	if question = strings.TrimSpace(question); question != "" {
		said = strings.TrimSuffix(said, "\n"+question)
	}
	said = strings.TrimSpace(said)
	return said, ok && said != ""
}

// recordAnswer keeps who answered r; an owner's answer after an automatic one replaces it.
func (r *TrackedRequest) recordAnswer(answer, by, from string, at int64) {
	r.ReplacedAt = 0
	if by == AnsweredByOwner && r.AnsweredBy == AnsweredByAuto {
		r.ReplacedAt = r.AnsweredAt
	}
	r.Answer, r.AnsweredBy, r.AnsweredFrom, r.AnsweredAt = clipN(answer, trackedTextMax), by, from, at
}

func (r *TrackedRequest) forgetAnswer() {
	r.Answer, r.AnsweredBy, r.AnsweredFrom, r.AnsweredAt, r.ReplacedAt = "", "", "", 0, 0
}

// aboutRequest is a message that answers a request from the panel or a notification.
var aboutRequest = regexp.MustCompile(`^About request #(\d{1,6}) \(`)

// ownerAnswerNote is what the agent's copy of the owner's message says when it answers a
// request: that it is theirs, when they gave it, and that it replaces an automatic answer.
func (m *Manager) ownerAnswerNote(s *Session, text string) string {
	if m.State == "" {
		return ""
	}
	text = strings.TrimSpace(text)
	id := 0
	if hit := aboutRequest.FindStringSubmatch(text); hit != nil {
		id, _ = strconv.Atoi(hit[1])
	}
	for _, r := range m.TrackedRequests(requestScope(s.Info())).Items {
		if r.AnsweredBy != AnsweredByOwner || time.Since(time.UnixMilli(r.AnsweredAt)) > time.Hour {
			continue
		}
		said := strings.TrimSuffix(r.Answer, "…")
		if r.ID != id && (id != 0 || r.AnsweredFrom != fromChat || !strings.HasPrefix(text, said)) || !strings.Contains(text, said) {
			continue
		}
		note := fmt.Sprintf("the answer to request #%d is %s.", r.ID, r.answerStamp())
		if r.ReplacedAt != 0 {
			note += fmt.Sprintf(" It replaces the automatic answer of %s, which was not the owner's.", clockUTC(r.ReplacedAt))
		}
		return note
	}
	return ""
}

// dropAutoAnswers withdraws automatic answers to the requests in ids that still wait in a
// chat's queue: the owner has answered those.
func (m *Manager) dropAutoAnswers(sessions []*Session, ids []int) {
	for _, s := range sessions {
		var gone []string
		changed := map[string]string{}
		s.mu.Lock()
		s.queue = slices.DeleteFunc(s.queue, func(q queuedMsg) bool {
			_, keep := withoutAutoAnswers(q.text, ids)
			if !keep {
				gone = append(gone, q.item)
			}
			return !keep
		})
		for i := range s.queue {
			if text, _ := withoutAutoAnswers(s.queue[i].text, ids); text != s.queue[i].text {
				s.queue[i].text = text
				changed[s.queue[i].item] = text
			}
		}
		n := len(s.queue)
		s.mu.Unlock()
		if len(gone) > 0 {
			s.update(func(i *Info) { i.Queued = n })
		}
		for _, id := range gone {
			s.remove(id)
		}
		for id, text := range changed {
			s.modify(id, func(it *Item) { it.Text = text })
		}
	}
}

// withoutAutoAnswers takes the automatic answers to ids out of a tellAnswered message; keep is
// false when it has no other.
func withoutAutoAnswers(text string, ids []int) (rest string, keep bool) {
	if !aboutRequest.MatchString(text) || !strings.Contains(text, autoMark) {
		return text, true
	}
	var lines []string
	left, dropped := 0, 0
	for _, line := range strings.Split(text, "\n") {
		if hit := aboutRequest.FindStringSubmatch(line); hit != nil && strings.Contains(line, autoMark) {
			if id, _ := strconv.Atoi(hit[1]); slices.Contains(ids, id) {
				dropped++
				continue
			}
			left++
		}
		lines = append(lines, line)
	}
	if dropped == 0 {
		return text, true
	}
	return strings.Join(lines, "\n"), left > 0
}

// panelLoaded records that the owner's Requests panel loaded the list for scope.
func (m *Manager) panelLoaded(scope string) {
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	m.requestsLocked(scope).PanelAt = nowMS()
}
