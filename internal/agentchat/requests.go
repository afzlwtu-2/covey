// The owner's requests: what they asked for in a project's chats, each with a status that agents keep current through the Covey MCP (`requests`), so nothing is forgotten in a long chat or a handoff. One list per project folder (a Quick chat has its own) in STATE/agentchat/requests/; every chat of the project shows it, and each message reminds the agent of it.
package agentchat

import (
	"encoding/json"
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
	maxOpenTracked   = 200
	maxClosedTracked = 100 // older finished requests leave the list
	maxTrackedPerPut = 40
	trackedTitleMax  = 120
	trackedTextMax   = 2000
	maxTrackedOption = 4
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
	// Chat is the chat it was added in, with its title then.
	Chat      string `json:"chat,omitempty"`
	ChatTitle string `json:"chat_title,omitempty"`
	Created   int64  `json:"created"` // Unix ms
	Updated   int64  `json:"updated"`
}

func (r TrackedRequest) open() bool { return r.Status != TrackDone && r.Status != TrackDropped }

// RequestList is a project's (or a Quick chat's) requests, in the order they were added.
type RequestList struct {
	Scope string           `json:"scope"`
	Rev   int64            `json:"rev"`
	Next  int              `json:"next"`
	Items []TrackedRequest `json:"items"`
}

// RequestCounts is the list in a chat's description; Rev changes with the list.
type RequestCounts struct {
	Rev        int64 `json:"rev"`
	Open       int   `json:"open"`
	InProgress int   `json:"in_progress,omitempty"`
	Blocked    int   `json:"blocked,omitempty"`
	Total      int   `json:"total"`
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
}

func (l *RequestList) counts() *RequestCounts {
	if l == nil || len(l.Items) == 0 {
		return nil
	}
	c := &RequestCounts{Rev: l.Rev, Total: len(l.Items)}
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

func requestDirScope(dir string) string {
	dir = filepath.Clean(dir)
	parts := strings.Split(dir, string(filepath.Separator))
	for n, p := range parts {
		// makeWorktree: PROJECT.covey/CHAT[/SUBFOLDER].
		if base, ok := strings.CutSuffix(p, ".covey"); ok && base != "" && n+1 < len(parts) {
			dir = strings.Join(append(append(slices.Clone(parts[:n]), base), parts[n+2:]...), string(filepath.Separator))
			break
		}
	}
	return "dir:" + dir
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
	return l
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
	next := *cur
	next.Items = slices.Clone(cur.Items)
	if err := next.apply(chat, changes, owner); err != nil {
		m.reqMu.Unlock()
		return RequestList{}, err
	}
	next.Rev++
	b, _ := json.MarshalIndent(next, "", " ")
	err := os.MkdirAll(filepath.Dir(m.requestsFile(scope)), 0o700)
	if err == nil {
		err = writeAtomic(m.requestsFile(scope), b)
	}
	if err != nil {
		m.reqMu.Unlock()
		return RequestList{}, err
	}
	m.reqLists[scope] = &next
	counts := next.counts()
	m.reqMu.Unlock()
	if counts == nil {
		counts = &RequestCounts{Rev: next.Rev} // the last one was removed: clients read again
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
		if owner {
			s.forgetRequestsTold()
		}
	}
	return m.TrackedRequests(scope), nil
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
				return fmt.Errorf("%w: there is no request #%d", ErrBadRequest, c.ID)
			}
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
		if c.Title != nil && trackedLine(*c.Title) != "" {
			r.Title = trackedLine(*c.Title)
		}
		if c.Detail != nil {
			r.Detail = clipN(strings.TrimSpace(*c.Detail), trackedTextMax)
		}
		if c.Status != nil {
			r.Status = *c.Status
		}
		if c.Note != nil {
			r.Note = clipN(strings.TrimSpace(*c.Note), trackedTextMax)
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
	if _, _, slash := slashCommand(text); slash || s.quiet || m.State == "" || !m.operatorNotesOn() {
		return ""
	}
	list := m.TrackedRequests(requestScope(s.Info()))
	s.mu.Lock()
	told := s.requestsTold
	s.requestsTold = true
	s.mu.Unlock()
	var open []string
	n := 0
	for _, r := range list.Items {
		if !r.open() {
			continue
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
	if told {
		fmt.Fprintf(&b, "record any new request above with the covey MCP tool `requests` and keep each status current; %d open.", n)
	} else {
		b.WriteString("the owner follows their requests in a panel that you keep current with the covey MCP tool `requests`. " +
			"Add every separate thing this message asks for as its own item with a short title, also when it arrives while you work on something else; " +
			"set in_progress when you start one, done only once it is finished and checked (note: the result in a few words), blocked when it needs the owner (note: one plain question they can answer in the panel, options: the answers to offer). " +
			"Plain questions and chat need no item.")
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
		send(w, m.TrackedRequests(requestScope(s.Info())))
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
		reply(w, l, err)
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
			send(w, m.TrackedRequests(scope))
		}
	})
	mux.HandleFunc("POST "+Prefix+"/requests", func(w http.ResponseWriter, r *http.Request) {
		scope, ok := dir(w, r)
		var req put
		if !ok || !decode(w, r, &req) {
			return
		}
		l, err := m.ChangeRequests(scope, nil, req.Items, !req.Agent)
		reply(w, l, err)
	})
}
