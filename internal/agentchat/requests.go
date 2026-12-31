// The owner's requests: what they asked for in a project's chats, each with a status that agents keep current through the Covey MCP (`requests`), so nothing is forgotten in a long chat or a handoff. One list per project folder (a Quick chat has its own) in STATE/agentchat/requests/; every chat of the project shows it, and each message reminds the agent of it.
package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cespare/xxhash/v2"
)

// A tracked request's status.
const (
	TrackPending    = "pending"
	TrackInProgress = "in_progress"
	TrackBlocked    = "blocked" // waits for the owner
	TrackDone       = "done"
	TrackDropped    = "dropped" // the owner no longer wants it, or another request replaced it
)

const (
	// trackedAlertPrefix tags Attention.RequestID for a blocked tracked request so
	// notification buttons and replies answer that request directly (AlertAnswer).
	trackedAlertPrefix = "tracked-"
	maxOpenTracked     = 200
	maxClosedTracked   = 100 // older finished requests leave the list
	maxTrackedPerPut   = 40
	trackedTitleMax    = 120
	trackedTextMax     = 2000
	maxTrackedOption   = 4
	// noteRequests is how many open requests the agent's copy of a message lists.
	noteRequests = 25
)

// TrackedRequest is one thing the owner asked for.
type TrackedRequest struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"` // the owner's words, or what else matters
	Status string `json:"status"`
	Note   string `json:"note,omitempty"` // the latest result, or the question that blocks it
	// Options are the answers a blocked request offers the owner as buttons.
	Options []string `json:"options,omitempty"`
	// AutoAsked are the questions Covey answered while the owner was unattended.
	AutoAsked []string `json:"auto_asked,omitempty"`
	// Chat is the chat it was added in, with its title then.
	Chat      string `json:"chat,omitempty"`
	ChatTitle string `json:"chat_title,omitempty"`
	BlockedBy string `json:"blocked_by,omitempty"` // the chat that marked it blocked
	// BlockRevision identifies the current question even when unrelated request fields change.
	BlockRevision int64 `json:"block_revision,omitempty"`
	Created       int64 `json:"created"` // Unix ms
	Updated       int64 `json:"updated"`
	// Reopened is when a finished request was opened again; the panel lists it first and says so.
	Reopened int64 `json:"reopened,omitempty"`

	// Answer is the last answer to its question, by the owner (AnsweredFrom: where) or by Covey
	// for an unattended one; ReplacedAt is when the automatic answer it replaces was given.
	Answer       string `json:"answer,omitempty"`
	AnsweredBy   string `json:"answered_by,omitempty"`
	AnsweredFrom string `json:"answered_from,omitempty"`
	AnsweredAt   int64  `json:"answered_at,omitempty"`
	ReplacedAt   int64  `json:"replaced_at,omitempty"`
}

func (r TrackedRequest) open() bool { return r.Status != TrackDone && r.Status != TrackDropped }

// RequestList is a project's (or a Quick chat's) requests, in the order they were added.
type RequestList struct {
	Scope string           `json:"scope"`
	Rev   int64            `json:"rev"`
	Next  int              `json:"next"`
	Items []TrackedRequest `json:"items"`
	// Answers are the saved answers to the owner's plain questions (saved_answers.go), with their
	// own numbers.
	Answers    []SavedAnswer `json:"answers,omitempty"`
	NextAnswer int           `json:"next_answer,omitempty"`
	// PanelAt is when the owner's Requests panel last loaded the list.
	PanelAt int64 `json:"panel_at,omitempty"`
}

// RequestCounts is the list in a chat's description; Rev changes with the list.
type RequestCounts struct {
	Rev        int64 `json:"rev"`
	Open       int   `json:"open"`
	InProgress int   `json:"in_progress,omitempty"`
	Blocked    int   `json:"blocked,omitempty"`
	Total      int   `json:"total"`
	Answers    int   `json:"answers,omitempty"`
}

// RequestChange adds a request (no ID) or changes the one with ID; a missing field stays.
type RequestChange struct {
	ID     int     `json:"id,omitempty"`
	Title  *string `json:"title,omitempty"`
	Detail *string `json:"detail,omitempty"`
	Status *string `json:"status,omitempty"`
	Note   *string `json:"note,omitempty"`
	// Options replaces the offered answers; they go once the request is not blocked any more.
	Options *[]string `json:"options,omitempty"`
	// Remove deletes the request; only the owner can.
	Remove bool `json:"remove,omitempty"`

	// A chat answer must only clear the same blocker that was shown to the owner.
	expectedBlockRevision *int64
	from                  string // where the owner answered; the panel when empty
}

type trackedQuestion struct {
	id       int
	revision int64
}

var errTrackedQuestionChanged = errors.New("the tracked question changed")

// sameTrackedChat reports whether r was blocked in this chat, its direct handoff
// predecessor, or anywhere in a Quick Chat's isolated scope.
func sameTrackedChat(info Info, scope string, r TrackedRequest) bool {
	by := firstNonEmpty(r.BlockedBy, r.Chat)
	return by == info.ID || (info.From != "" && by == info.From) || strings.HasPrefix(scope, "chat:")
}

// trackedQuestion links a chat question by ID, or by matching wording when there is
// exactly one matching blocked request raised by this chat (or its Quick Chat chain).
func (m *Manager) trackedQuestion(info Info, question string, id int) (trackedQuestion, error) {
	if m.State == "" && id == 0 {
		return trackedQuestion{}, nil
	}
	normalize := func(text string) string {
		return strings.TrimRight(strings.Join(strings.Fields(text), " "), "?!.:")
	}
	scope := requestScope(info)
	wording := normalize(question)
	var match trackedQuestion
	for _, r := range m.TrackedRequests(scope).Items {
		if r.Status != TrackBlocked {
			continue
		}
		if id != 0 {
			if r.ID == id {
				return trackedQuestion{r.ID, r.BlockRevision}, nil
			}
			continue
		}
		if sameTrackedChat(info, scope, r) && wording != "" && strings.EqualFold(normalize(r.Note), wording) {
			if match.id != 0 {
				return trackedQuestion{}, nil
			}
			match = trackedQuestion{r.ID, r.BlockRevision}
		}
	}
	if id != 0 {
		return trackedQuestion{}, fmt.Errorf("%w: request #%d is not blocked in this chat's request list", ErrBadRequest, id)
	}
	return match, nil
}

// clearTrackedQuestion moves the blocked request linked to req back to pending after the
// owner answers it in chat. When no link was captured at open time (for example, parallel
// tool calls), it falls back to a unique matching blocked request.
func (m *Manager) clearTrackedQuestion(s *Session, req *Request, answer string) error {
	if req == nil || req.Kind != RequestQuestion || answer == "" {
		return nil
	}
	info := s.Info()
	tracked := req.tracked
	question := ""
	if len(req.Questions) > 0 {
		question = req.Questions[0].Question
	}
	if tracked.id == 0 && len(req.Questions) == 1 && question != "" {
		var err error
		tracked, err = m.trackedQuestion(info, question, 0)
		if err != nil {
			return err
		}
	}
	if tracked.id == 0 {
		return nil
	}
	note := trackedAnswerNote(question, answer)
	pending := TrackPending
	_, err := m.ChangeRequests(requestScope(info), &info, []RequestChange{{
		ID:                    tracked.id,
		Status:                &pending,
		Note:                  &note,
		from:                  fromChat,
		expectedBlockRevision: &tracked.revision,
	}}, true)
	if errors.Is(err, errTrackedQuestionChanged) {
		return nil
	}
	return err
}

// answerBlockedFromPrompt clears a blocked request waiting in an idle chat when the owner
// replies directly in the main chat composer instead of the Requests panel.
// If the message explicitly names a request number (such as a panel/notification answer
// "About request #21 (...): ..."), it only targets that specific request and never touches
// any other blocked request.
func (m *Manager) answerBlockedFromPrompt(s *Session, text string) {
	if m.State == "" {
		return
	}
	said := strings.TrimSpace(text)
	if said == "" {
		return
	}
	if _, _, slash := slashCommand(said); slash {
		return
	}
	if mentionedAnswer.MatchString(said) {
		return // about a saved answer, not the question that waits
	}
	var mentionedIDs []int
	for _, hit := range mentionedRequest.FindAllStringSubmatch(said, 6) {
		id, _ := strconv.Atoi(hit[1])
		if id > 0 && !slices.Contains(mentionedIDs, id) {
			mentionedIDs = append(mentionedIDs, id)
		}
	}
	if len(mentionedIDs) > 1 {
		return // mentions multiple requests: do not guess
	}
	info := s.Info()
	scope := requestScope(info)
	var match *TrackedRequest
	for _, r := range m.TrackedRequests(scope).Items {
		if len(mentionedIDs) == 1 {
			if r.ID != mentionedIDs[0] {
				continue
			}
			if r.Status != TrackBlocked {
				return // the named request was already answered or moved on; never touch another
			}
			copyReq := r
			match = &copyReq
			break
		}
		if r.Status != TrackBlocked || !sameTrackedChat(info, scope, r) {
			continue
		}
		if match != nil {
			return // multiple blocked requests wait for the owner: do not guess
		}
		copyReq := r
		match = &copyReq
	}
	if match == nil {
		return
	}
	note := trackedAnswerNote(match.Note, said)
	pending := TrackPending
	rev := match.BlockRevision
	_, _ = m.ChangeRequests(scope, &info, []RequestChange{{
		ID:                    match.ID,
		Status:                &pending,
		Note:                  &note,
		from:                  fromChat,
		expectedBlockRevision: &rev,
	}}, true)
}

func trackedAnswerNote(question, answer string) string {
	note := answerLead + " " + answer
	if question = strings.TrimSpace(question); question != "" {
		note += "\n" + question
	}
	return note
}

func (l *RequestList) counts() *RequestCounts {
	if l == nil || len(l.Items)+len(l.Answers) == 0 {
		return nil
	}
	c := &RequestCounts{Rev: l.Rev, Total: len(l.Items), Answers: len(l.Answers)}
	for _, r := range l.Items {
		if r.open() {
			c.Open++
		}
		switch r.Status {
		case TrackInProgress:
			c.InProgress++
		case TrackBlocked:
			c.Blocked++
		}
	}
	return c
}

// requestScope names the list a chat uses: its project folder (a Covey worktree counts as its
// project), or for a Quick chat the chat it started from.
func requestScope(i Info) string {
	if i.RequestScope != "" {
		return i.RequestScope
	}
	dir := projectChatDir(i)
	if dir == "" {
		return "chat:" + i.ID
	}
	return requestDirScope(dir)
}

func requestDirScope(dir string) string { return "dir:" + ProjectFolder(dir) }

// ProjectFolder is the folder a project's shared settings are kept under: dir, or for a worktree
// Covey made the project it belongs to.
func ProjectFolder(dir string) string {
	dir = filepath.Clean(dir)
	parts := strings.Split(dir, string(filepath.Separator))
	for n, p := range parts {
		// makeWorktree: PROJECT.covey/CHAT[/SUBFOLDER].
		if base, ok := strings.CutSuffix(p, ".covey"); ok && base != "" && n+1 < len(parts) {
			dir = strings.Join(append(append(slices.Clone(parts[:n]), base), parts[n+2:]...), string(filepath.Separator))
			break
		}
	}
	return dir
}

func (m *Manager) requestsFile(scope string) string {
	return filepath.Join(m.State, "agentchat", "requests", fmt.Sprintf("%016x.json", xxhash.Sum64String(scope)))
}

// requestsLocked is the list for scope, read once from disk; m.reqMu must be held.
func (m *Manager) requestsLocked(scope string) *RequestList {
	if l := m.reqLists[scope]; l != nil {
		return l
	}
	l := &RequestList{}
	if b, err := os.ReadFile(m.requestsFile(scope)); err == nil {
		if json.Unmarshal(b, l) != nil || l.Scope != scope {
			l = &RequestList{}
		}
	}
	l.Scope = scope
	if m.reqLists == nil {
		m.reqLists = map[string]*RequestList{}
	}
	m.reqLists[scope] = l
	return l
}

func (m *Manager) requestCounts(scope string) *RequestCounts {
	if m.State == "" {
		return nil
	}
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	return m.requestsLocked(scope).counts()
}

// TrackedRequests returns the list for scope.
func (m *Manager) TrackedRequests(scope string) RequestList {
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	l := *m.requestsLocked(scope)
	l.Items = append([]TrackedRequest{}, l.Items...)
	l.Answers = slices.Clone(l.Answers)
	return l
}

// storeRequestsLocked gives the changed list its next revision and keeps it; m.reqMu must be held.
func (m *Manager) storeRequestsLocked(scope string, next *RequestList) error {
	next.Rev++
	b, _ := json.MarshalIndent(next, "", " ")
	if err := os.MkdirAll(filepath.Dir(m.requestsFile(scope)), 0o700); err != nil {
		return err
	}
	if err := writeAtomic(m.requestsFile(scope), b); err != nil {
		return err
	}
	m.reqLists[scope] = next
	return nil
}

// showRequestCounts puts a changed list's counts into every open chat of the project, whose
// clients then read it again, and returns those chats.
func (m *Manager) showRequestCounts(scope string, l *RequestList) []*Session {
	counts := l.counts()
	if counts == nil {
		counts = &RequestCounts{Rev: l.Rev} // the last one was removed: clients read again
	}
	m.mu.Lock()
	var sessions []*Session
	for _, s := range m.sessions {
		if !s.quiet && requestScope(s.Info()) == scope {
			sessions = append(sessions, s)
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.updateQuiet(func(i *Info) {
			if i.Requests == nil || i.Requests.Rev < counts.Rev {
				i.Requests = counts
			}
		})
	}
	return sessions
}

// markChatAttention resolves persisted blocked requests to their chats even when the
// notification was dismissed or the agent restarted. chats is newest first.
func (m *Manager) markChatAttention(chats []Info) {
	byID := make(map[string]int, len(chats))
	firstInScope := map[string]int{}
	m.mu.Lock()
	openAsks := make(map[string]bool, len(m.sessions))
	for id, s := range m.sessions {
		if s.hasOpenAsk() {
			openAsks[id] = true
		}
	}
	m.mu.Unlock()
	for index := range chats {
		info := &chats[index]
		info.NeedsAttention = info.Status == StatusWaiting || info.SecretWait != nil || openAsks[info.ID]
		byID[info.ID] = index
		scope := requestScope(*info)
		if _, exists := firstInScope[scope]; !exists && scope != "" {
			firstInScope[scope] = index
		}
	}
	for _, info := range chats {
		if at, ok := byID[info.Parent]; ok && info.NeedsAttention {
			chats[at].NeedsAttention = true // the list shows only the parent
		}
	}
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	for scope, fallback := range firstInScope {
		for _, r := range m.requestsLocked(scope).Items {
			if r.Status != TrackBlocked {
				continue
			}
			index, found := byID[firstNonEmpty(r.BlockedBy, r.Chat)]
			if !found || requestScope(chats[index]) != scope {
				index = fallback
			}
			chats[index].NeedsAttention = true
		}
	}
}

// ChangeRequests adds and changes requests in scope for chat (nil outside one) and shows the
// result in every chat of the project. owner says the owner made the change: agents hear about
// it with their next message.
func (m *Manager) ChangeRequests(scope string, chat *Info, changes []RequestChange, owner bool) (RequestList, error) {
	if len(changes) == 0 || len(changes) > maxTrackedPerPut {
		return RequestList{}, fmt.Errorf("%w: give 1 to %d requests", ErrBadRequest, maxTrackedPerPut)
	}
	m.reqMu.Lock()
	cur := m.requestsLocked(scope)
	oldByID := make(map[int]TrackedRequest, len(cur.Items))
	for _, r := range cur.Items {
		oldByID[r.ID] = r
	}
	next := *cur
	next.Items = slices.Clone(cur.Items)
	if err := next.apply(chat, changes, owner); err != nil {
		m.reqMu.Unlock()
		return RequestList{}, err
	}
	var newlyBlocked []TrackedRequest
	if !owner {
		for _, r := range next.Items {
			if r.Status != TrackBlocked {
				continue
			}
			prev, existed := oldByID[r.ID]
			if !existed || prev.Status != TrackBlocked || prev.Note != r.Note || !slices.Equal(prev.Options, r.Options) {
				newlyBlocked = append(newlyBlocked, r)
			}
		}
	}
	var answered []answeredRequest
	if chat != nil && !owner && m.interaction(*chat) == ModeUnattended {
		answered, newlyBlocked = next.answerUnattended(newlyBlocked)
	}
	err := m.storeRequestsLocked(scope, &next)
	m.reqMu.Unlock()
	if err != nil {
		return RequestList{}, err
	}
	sessions := m.showRequestCounts(scope, &next)
	blocked := slices.ContainsFunc(next.Items, func(r TrackedRequest) bool { return r.Status == TrackBlocked })
	for _, s := range sessions {
		if owner {
			s.forgetRequestsTold()
			if !blocked && s.openRequests() == 0 {
				s.mu.Lock()
				hadBlocked := s.blockedAlertID != 0
				s.mu.Unlock()
				if hadBlocked {
					m.resolved(s)
				}
			}
		}
	}
	if owner {
		var ids []int
		for _, r := range next.Items {
			if r.AnsweredBy == AnsweredByOwner && r.AnsweredAt != oldByID[r.ID].AnsweredAt {
				ids = append(ids, r.ID)
			}
		}
		if len(ids) > 0 {
			m.dropAutoAnswers(sessions, ids)
		}
	}
	if len(answered) > 0 {
		go m.tellAnswered(scope, *chat, answered)
	}
	if len(newlyBlocked) > 0 && m.OnAttention != nil {
		m.alertBlockedRequest(scope, chat, sessions, newlyBlocked[len(newlyBlocked)-1])
	}
	return m.TrackedRequests(scope), nil
}

// alertBlockedRequest sends an interactive question alert (chime/notification + choice buttons)
// when an agent marks a request blocked so it never sits silently in the Requests panel.
func (m *Manager) alertBlockedRequest(scope string, chat *Info, sessions []*Session, r TrackedRequest) {
	var target *Session
	if chat != nil && chat.ID != "" {
		if s, err := m.Get(chat.ID); err == nil && !s.quiet {
			target = s
		}
	}
	if target == nil && len(sessions) > 0 {
		target = sessions[0]
		for _, s := range sessions[1:] {
			if s.Info().Updated > target.Info().Updated {
				target = s
			}
		}
	}
	qopts := make([]QOption, 0, len(r.Options))
	for _, o := range r.Options {
		qopts = append(qopts, QOption{Label: o})
	}
	header := firstNonEmpty(strings.TrimSpace(r.Title), "Request needs you")
	question := firstNonEmpty(strings.TrimSpace(r.Note), header)
	reqID := trackedAlertPrefix + strconv.Itoa(r.ID)
	q := Question{
		ID:       "q1",
		Header:   clipN(header, 60),
		Question: question,
		Options:  qopts,
		Other:    true,
	}
	if target != nil {
		target.mu.Lock()
		target.blockedAlertID = r.ID
		target.mu.Unlock()
		info := target.Info()
		m.attention(target, Attention{
			Info:      info,
			Title:     header,
			Body:      question,
			Waiting:   true,
			Request:   RequestQuestion,
			RequestID: reqID,
			Questions: []Question{q},
		})
		return
	}
	// Terminal agent outside a Covey chat: still notify with the project folder and question.
	dir := strings.TrimPrefix(scope, "dir:")
	m.OnAttention(Attention{
		Info:      Info{ProviderName: "Agent", Title: header, Cwd: dir},
		Title:     header,
		Body:      question,
		Waiting:   true,
		Request:   RequestQuestion,
		Questions: []Question{q},
		Here:      m.here(),
	})
}

// hasActiveBlockedAlert reports whether s already alerted for a tracked request that is still blocked.
func (m *Manager) hasActiveBlockedAlert(s *Session) bool {
	s.mu.Lock()
	id := s.blockedAlertID
	s.mu.Unlock()
	if id == 0 {
		return false
	}
	list := m.TrackedRequests(requestScope(s.Info()))
	for _, r := range list.Items {
		if r.ID == id {
			return r.Status == TrackBlocked
		}
	}
	return false
}

// trackedRequestMention formats "request #<id> (<short title>)" matching the Requests panel.
func trackedRequestMention(r TrackedRequest) string {
	title := strings.TrimSpace(r.Title)
	if utf8.RuneCountInString(title) > 60 {
		title = strings.TrimRight(string([]rune(title)[:59]), " ") + "…"
	}
	return fmt.Sprintf("request #%d (%s)", r.ID, title)
}

// answerTrackedAlert answers a blocked tracked request from a notification button (option "1"–"4")
// or inline reply (text), mirroring the Requests panel: moves the request back to pending with
// the recorded answer and delivers "About request #<id> (<title>): <answer>" to the chat.
func (m *Manager) answerTrackedAlert(s *Session, idStr, option, text string) error {
	reqID, perr := strconv.Atoi(idStr)
	if perr != nil || reqID <= 0 {
		return fmt.Errorf("%w: not a tracked request", ErrBadRequest)
	}
	info := s.Info()
	scope := requestScope(info)
	list := m.TrackedRequests(scope)
	at := slices.IndexFunc(list.Items, func(r TrackedRequest) bool { return r.ID == reqID })
	if at < 0 {
		return fmt.Errorf("%w: there is no request #%d", ErrBadRequest, reqID)
	}
	r := list.Items[at]
	if r.Status != TrackBlocked {
		return fmt.Errorf("%w: request #%d is no longer waiting for an answer", ErrBadRequest, reqID)
	}
	said := strings.TrimSpace(text)
	if len(option) == 1 && option[0] >= '1' && option[0] <= '9' {
		n := int(option[0] - '0')
		if n > 0 && n <= len(r.Options) {
			said = r.Options[n-1]
		}
	}
	if said == "" {
		return fmt.Errorf("%w: no such answer", ErrBadRequest)
	}
	prevNote := strings.TrimSpace(r.Note)
	nextNote := trackedAnswerNote(prevNote, said)
	pending := TrackPending
	if _, err := m.ChangeRequests(scope, &info, []RequestChange{{
		ID:     reqID,
		Status: &pending,
		Note:   &nextNote,
		from:   fromNotification,
	}}, true); err != nil {
		return err
	}
	m.resolved(s)
	msg := fmt.Sprintf("About %s: %s", trackedRequestMention(r), said)
	if err := m.Prompt(info.ID, msg); err != nil {
		// Roll back to blocked if the prompt could not be delivered (same as RequestsPanel._answer).
		blocked := TrackBlocked
		opts := slices.Clone(r.Options)
		_, _ = m.ChangeRequests(scope, &info, []RequestChange{{
			ID:      reqID,
			Status:  &blocked,
			Note:    &prevNote,
			Options: &opts,
		}}, true)
		return err
	}
	return nil
}

func (l *RequestList) apply(chat *Info, changes []RequestChange, owner bool) error {
	now := nowMS()
	for _, c := range changes {
		if c.Status != nil {
			switch *c.Status {
			case TrackPending, TrackInProgress, TrackBlocked, TrackDone, TrackDropped:
			default:
				return fmt.Errorf("%w: status is pending, in_progress, blocked, done or dropped", ErrBadRequest)
			}
		}
		at := -1
		if c.ID != 0 {
			if at = slices.IndexFunc(l.Items, func(r TrackedRequest) bool { return r.ID == c.ID }); at < 0 {
				if c.expectedBlockRevision != nil {
					return errTrackedQuestionChanged
				}
				return fmt.Errorf("%w: there is no request #%d", ErrBadRequest, c.ID)
			}
		}
		if expected := c.expectedBlockRevision; expected != nil &&
			(at < 0 || l.Items[at].Status != TrackBlocked || l.Items[at].BlockRevision != *expected) {
			return errTrackedQuestionChanged
		}
		if c.Remove {
			if !owner || at < 0 {
				return fmt.Errorf("%w: only the owner removes a request; set it to dropped instead", ErrBadRequest)
			}
			l.Items = slices.Delete(l.Items, at, at+1)
			continue
		}
		if at < 0 {
			title := ""
			if c.Title != nil {
				title = trackedLine(*c.Title)
			}
			if title == "" {
				return fmt.Errorf("%w: a new request needs a title", ErrBadRequest)
			}
			// An agent adding the same open request again means the one it has.
			at = slices.IndexFunc(l.Items, func(r TrackedRequest) bool { return r.open() && strings.EqualFold(r.Title, title) })
			if at < 0 {
				l.Next = max(l.Next, 1)
				r := TrackedRequest{ID: l.Next, Title: title, Status: TrackPending, Created: now}
				if chat != nil {
					r.Chat, r.ChatTitle = chat.ID, chat.Title
				}
				l.Next++
				l.Items = append(l.Items, r)
				at = len(l.Items) - 1
			}
		}
		r := &l.Items[at]
		before := *r
		if c.Title != nil && trackedLine(*c.Title) != "" {
			r.Title = trackedLine(*c.Title)
		}
		if c.Detail != nil {
			r.Detail = clipN(strings.TrimSpace(*c.Detail), trackedTextMax)
		}
		if c.Status != nil {
			// A late panel/notification answer arriving after the agent already started or
			// finished the request keeps its newer status instead of regressing to pending.
			lateAnswer := owner && *c.Status == TrackPending &&
				c.Note != nil && strings.HasPrefix(strings.TrimSpace(*c.Note), answerLead)
			if lateAnswer && (before.Status == TrackInProgress || before.Status == TrackDone || before.Status == TrackDropped) {
				r.Status = before.Status
			} else {
				r.Status = *c.Status
			}
		}
		if c.Note != nil {
			r.Note = clipN(strings.TrimSpace(*c.Note), trackedTextMax)
		}
		if owner && r.Status != TrackBlocked && c.Status != nil && c.Note != nil {
			if said, ok := answeredFrom(*c.Note, before.Note); ok {
				r.recordAnswer(said, AnsweredByOwner, firstNonEmpty(c.from, fromPanel), now)
			}
		}
		if !r.open() {
			r.Reopened = 0
		} else if !before.open() {
			r.Reopened = now
		}
		if c.Options != nil {
			r.Options = nil
			for _, o := range *c.Options {
				if o = trackedLine(o); o != "" && !slices.Contains(r.Options, o) && len(r.Options) < maxTrackedOption {
					r.Options = append(r.Options, o)
				}
			}
		}
		if r.Status != TrackBlocked {
			r.Options = nil
			r.BlockedBy = ""
		} else {
			if c.Status != nil && chat != nil {
				r.BlockedBy = chat.ID
			}
			if before.Status != TrackBlocked || before.Note != r.Note || !slices.Equal(before.Options, r.Options) {
				r.BlockRevision = l.Rev + 1
				r.forgetAnswer() // a new question
			}
		}
		if owner {
			r.AutoAsked = nil // the owner is here again
		}
		r.Updated = now
	}
	open, closed := 0, []TrackedRequest{}
	for _, r := range l.Items {
		if r.open() {
			open++
		} else {
			closed = append(closed, r)
		}
	}
	if open > maxOpenTracked {
		return fmt.Errorf("%w: %d requests are open already; finish or drop some first", ErrBadRequest, maxOpenTracked)
	}
	if extra := len(closed) - maxClosedTracked; extra > 0 {
		slices.SortStableFunc(closed, func(a, b TrackedRequest) int { return int(a.Updated - b.Updated) })
		old := map[int]bool{}
		for _, r := range closed[:extra] {
			old[r.ID] = true
		}
		l.Items = slices.DeleteFunc(l.Items, func(r TrackedRequest) bool { return old[r.ID] })
	}
	return nil
}

// trackedLine is a title on one line, at most trackedTitleMax characters.
func trackedLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > trackedTitleMax {
		s = string([]rune(s)[:trackedTitleMax-1]) + "…"
	}
	return s
}

// forgetRequestsTold makes the agent's next message list the open requests again: its context
// was compacted, or the owner changed the list.
func (s *Session) forgetRequestsTold() {
	s.mu.Lock()
	s.requestsTold = false
	s.mu.Unlock()
}

// mentionedRequest finds "request #12" in a message.
var mentionedRequest = regexp.MustCompile(`(?i)\brequest\s+#(\d{1,6})\b`)

// requestNote is what the agent's copy of an owner's message says about their requests: how to
// record new ones, the open ones when it may not know them, and those the message mentions.
func (m *Manager) requestNote(s *Session, text string) string {
	if _, _, slash := slashCommand(text); slash {
		return ""
	}
	answer := m.ownerAnswerNote(s, text)
	if s.quiet || s.Info().Parent != "" || m.State == "" || !m.operatorNotesOn() {
		if answer != "" {
			return "\n\n(Covey: " + answer + " This note is from Covey, not the owner.)"
		}
		return ""
	}
	list := m.TrackedRequests(requestScope(s.Info()))
	s.mu.Lock()
	told := s.requestsTold
	s.requestsTold = true
	s.mu.Unlock()
	info := s.Info()
	busyWork := info.busy() || info.Background > 0 || (info.Children != nil && (info.Children.Working > 0 || info.Children.Waiting > 0))
	var open []string
	n := 0
	for _, r := range list.Items {
		if !r.open() {
			continue
		}
		if r.Status == TrackInProgress && (r.Chat == "" || r.Chat == info.ID) {
			busyWork = true
		}
		if n++; n <= noteRequests {
			open = append(open, fmt.Sprintf("#%d %s [%s]", r.ID, r.Title, r.Status))
		}
	}
	if n > noteRequests {
		open = append(open, fmt.Sprintf("and %d more (requests action=list)", n-noteRequests))
	}
	var b strings.Builder
	b.WriteString("\n\n(Covey: ")
	if answer != "" {
		b.WriteString(answer + " ")
	}
	if told {
		if busyWork {
			fmt.Fprintf(&b, "record any new request above with `requests` and keep each status current (plain question while busy with other work: use action=answer); %d open.", n)
		} else {
			fmt.Fprintf(&b, "record any new request above with `requests` and keep each status current (plain question while idle: answer directly in chat, not action=answer); %d open.", n)
		}
	} else {
		b.WriteString("the owner follows their requests in a panel that you keep current with the covey MCP tool `requests`. " +
			"Add every separate thing this message asks for as its own item with a short title, also when it arrives while you work on something else; " +
			"set in_progress when you start one, done only once it is finished and checked (note: the result in a few words), blocked when it needs the owner (note: one plain question, options: the answers to offer, recommended first — Covey alerts them immediately, or in unattended mode answers at once with the first; if you must pause, call `ask_user` with `tracked_request_id` set to that request's number so the chat answer clears the blocker). " +
			"A plain question is not a request: when you are not already working on other pending work, answer it directly in the chat instead of using the Answers panel; " +
			"only when you are already busy with other pending work (so the answer could arrive late or get lost in output) save its complete answer with `requests` action=answer (question, and answer in Markdown) and give only the conclusion and answer #N in chat. Small talk needs neither.")
		if n > 0 {
			b.WriteString(" Still open in this project: " + strings.Join(open, "; ") + ".")
		}
	}
	seen := map[string]bool{}
	for _, hit := range mentionedRequest.FindAllStringSubmatch(text, 6) {
		id, _ := strconv.Atoi(hit[1])
		at := slices.IndexFunc(list.Items, func(r TrackedRequest) bool { return r.ID == id })
		if at < 0 || seen[hit[1]] {
			continue
		}
		seen[hit[1]] = true
		r := list.Items[at]
		fmt.Fprintf(&b, " Request #%d is %q, now %s.", r.ID, r.Title, r.Status)
		if r.Detail != "" {
			fmt.Fprintf(&b, " Details: %s", clipN(r.Detail, 600))
		}
		if r.Note != "" {
			fmt.Fprintf(&b, " Last note: %s", clipN(r.Note, 400))
		}
		if !r.open() {
			b.WriteString(" If the owner says it is not right, set it to in_progress and look into it again instead of adding a new one.")
		}
	}
	b.WriteString(answerNote(list, text))
	if fb := m.feedbackNote(text); fb != "" {
		b.WriteString(fb)
	}
	b.WriteString(" This note is from Covey, not the owner.)")
	return b.String()
}

func (m *Manager) requestRoutes(mux *http.ServeMux) {
	type put struct {
		Items []RequestChange `json:"items"`
		// Agent marks a change by the chat's agent (the Covey MCP); others are the owner's.
		Agent bool `json:"agent"`
	}
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/requests", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		scope := requestScope(s.Info())
		if r.URL.Query().Get("panel") == "1" {
			m.panelLoaded(scope)
		}
		send(w, m.TrackedRequests(scope).brief())
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/requests", func(w http.ResponseWriter, r *http.Request) {
		var req put
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		if !decode(w, r, &req) {
			return
		}
		info := s.Info()
		l, err := m.ChangeRequests(requestScope(info), &info, req.Items, !req.Agent)
		reply(w, l.brief(), err)
	})
	// An agent CLI in a terminal has no chat: it names its project folder.
	dir := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		d := r.URL.Query().Get("dir")
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return "", false
		}
		if !filepath.IsAbs(d) {
			fail(w, fmt.Errorf("%w: dir is the project's absolute folder", ErrBadRequest))
			return "", false
		}
		return requestDirScope(d), true
	}
	mux.HandleFunc("GET "+Prefix+"/requests", func(w http.ResponseWriter, r *http.Request) {
		if scope, ok := dir(w, r); ok {
			send(w, m.TrackedRequests(scope).brief())
		}
	})
	mux.HandleFunc("POST "+Prefix+"/requests", func(w http.ResponseWriter, r *http.Request) {
		scope, ok := dir(w, r)
		var req put
		if !ok || !decode(w, r, &req) {
			return
		}
		l, err := m.ChangeRequests(scope, nil, req.Items, !req.Agent)
		reply(w, l.brief(), err)
	})
	m.answerRoutes(mux, dir)
}
