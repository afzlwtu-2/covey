// Moving a chat to another project folder: the chat stays the same one, with its history, tracked requests and saved answers, and its agent goes on in the new folder from the next message.
package agentchat

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// MovedChat tells the agent with its next message that its folder changed.
type MovedChat struct {
	At   int64  `json:"at"` // Unix ms
	From string `json:"from"`
	// Fresh: the agent could not reopen its own session in the new folder and started a new one.
	Fresh bool `json:"fresh,omitempty"`
}

// prompt is the note Covey puts before the owner's next message. Every agent gets the chat's ID:
// one may open its session without the conversation and not say so.
func (c *MovedChat) prompt(id, cwd string) string {
	lead := ""
	if c.Fresh {
		lead = " You could not reopen your session there and start without the earlier conversation."
	}
	return fmt.Sprintf("[Covey: at %s the owner moved this chat from %s to %s, which is now your working folder.%s "+
		"Follow this folder's own rules, lock and notes, release the old project's lock if you hold it, and change nothing "+
		"in the old folder unless asked. If you miss the earlier conversation, read it with the covey MCP tool chat_summary, chat ID %s.]",
		time.UnixMilli(c.At).UTC().Format(time.RFC3339), c.From, cwd, lead, id)
}

func (s *Session) takeMoved() string {
	info := s.Info()
	if info.Moved == nil {
		return ""
	}
	s.update(func(i *Info) { i.Moved = nil })
	return info.Moved.prompt(info.ID, info.Cwd)
}

// MoveChat makes cwd the folder of a chat that is not working. Requests and answers that came up
// in the chat go to the new project's list. Files stay where they are.
func (m *Manager) MoveChat(id, cwd string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	env := m.Launcher.environ()
	if cwd = strings.TrimSpace(cwd); !filepath.IsAbs(cwd) {
		return Info{}, fmt.Errorf("%w: choose the project's folder", ErrBadRequest)
	}
	cwd = filepath.Clean(cwd)
	if isHomeDir(cwd, env) || isQuickChatDir(cwd, env) {
		return Info{}, fmt.Errorf("%w: choose a project folder; a chat cannot move to %s", ErrBadRequest, cwd)
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return Info{}, fmt.Errorf("%w: folder %s does not exist", ErrBadRequest, cwd)
	}
	if !s.startMove() {
		return Info{}, fmt.Errorf("%w: the chat is already moving", ErrBusy)
	}
	defer s.endMove()
	// No turn can start in the old folder while it changes.
	s.busy.Lock()
	old, err := m.changeFolder(s, cwd)
	s.busy.Unlock()
	if err != nil || old == nil {
		return s.Info(), err
	}
	if err = m.moveRequests(*old, s.Info()); err != nil {
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "The chat moved, but its requests stayed in the old project: " + err.Error()})
	}
	m.registerChat(s) // the new project's alerts, modes and request counts
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Moved to " + cwd + ". The next message goes on there."})
	s.update(func(*Info) {})
	return s.Info(), nil
}

// changeFolder stops the agent and gives the chat its new folder; s.busy must be held. It returns
// the chat as it was, or nil when it is in cwd already.
func (m *Manager) changeFolder(s *Session, cwd string) (*Info, error) {
	old := s.Info()
	switch c := old.Children; {
	case !old.Quick && filepath.Clean(old.Cwd) == cwd:
		return nil, nil
	case old.Parent != "":
		return nil, fmt.Errorf("%w: keep this background chat as a normal chat first", ErrBadRequest)
	case old.Next != "":
		return nil, fmt.Errorf("%w: this chat's work went on in another chat; move that one", ErrBadRequest)
	case old.Worktree != "":
		return nil, fmt.Errorf("%w: this chat works in a Git worktree of its project, where its changes are, so it cannot move", ErrBadRequest)
	case old.busy() || old.Status == StatusStarting || old.Queued > 0 || old.Background > 0 || c != nil && c.Working+c.Waiting > 0:
		return nil, fmt.Errorf("%w: the chat is still working; stop it or wait until it has finished", ErrBusy)
	}
	if err := m.checkPromptTarget(s); err != nil {
		return nil, err
	}
	if loan := m.folderLentTo(cwd); loan != nil {
		return nil, fmt.Errorf("%w: that folder is lent to %s", ErrBusy, firstNonEmpty(loan.PeerName, loan.Peer))
	}
	s.stopDriver()
	ws := firstNonEmpty(m.folderWorkspace(cwd), InferWorkspace(cwd, m.Workspaces()))
	s.update(func(i *Info) {
		i.Cwd, i.Workspace, i.Quick, i.RequestScope = cwd, ws, false, ""
		if i.NativeID != "" {
			from := old.Cwd
			if i.Moved != nil {
				from = i.Moved.From // moved twice before the agent heard of it
			}
			i.Moved = &MovedChat{At: nowMS(), From: from}
		}
		if i.Status == StatusError {
			i.Status, i.Error = StatusSleeping, ""
		}
	})
	return &old, nil
}

// moveRequests takes the requests and answers of the chat (and of the chats it took over from)
// to the list of its new folder. A number nobody had there is kept.
func (m *Manager) moveRequests(old, now Info) error {
	from, to := requestScope(old), requestScope(now)
	if from == to {
		return nil
	}
	chats := map[string]bool{old.ID: true}
	for prev := old.From; prev != "" && !chats[prev]; {
		chats[prev] = true
		s, err := m.Get(prev)
		if err != nil {
			break
		}
		prev = s.Info().From
	}
	// A Quick chat's list is its own, whatever the items say.
	all := strings.HasPrefix(from, "chat:")
	m.reqMu.Lock()
	src, dst := *m.requestsLocked(from), *m.requestsLocked(to)
	dst.Items, dst.Answers = slices.Clone(dst.Items), slices.Clone(dst.Answers)
	number := func(next *int, id int) int {
		id = max(id, *next, 1)
		*next = id + 1
		return id
	}
	var items []TrackedRequest
	var answers []SavedAnswer
	moved := 0
	for _, r := range src.Items {
		if !all && !chats[r.Chat] {
			items = append(items, r)
			continue
		}
		r.ID = number(&dst.Next, r.ID)
		dst.Items = append(dst.Items, r)
		moved++
	}
	for _, a := range src.Answers {
		if !all && !chats[a.Chat] {
			answers = append(answers, a)
			continue
		}
		a.ID = number(&dst.NextAnswer, a.ID)
		dst.Answers = append(dst.Answers, a)
		moved++
	}
	var err error
	if moved > 0 {
		src.Items, src.Answers = items, answers
		// The copy is saved first: a failure leaves an item twice rather than nowhere.
		if err = m.storeRequestsLocked(to, &dst); err == nil {
			err = m.storeRequestsLocked(from, &src)
		}
	}
	m.reqMu.Unlock()
	if moved > 0 {
		m.showRequestCounts(from, &src)
		m.showRequestCounts(to, &dst)
	}
	if err != nil {
		return errors.New("they could not be saved")
	}
	return nil
}
