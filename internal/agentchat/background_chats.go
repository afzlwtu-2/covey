// Background chats: chats an agent starts with other agents from its own chat. They stay out of the chat list, belong to the chat that started them (its app bar lists them), report back to it when a turn ends, and go away with it.
package agentchat

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// maxChildren is how many background chats one chat may hold at a time.
	maxChildren = 6
	// childKeep is how long an unused background chat stays before Covey removes it.
	childKeep = 7 * 24 * time.Hour
	// Limits for the files copied into a background chat's private folder.
	maxChildFiles     = 20
	maxChildFileBytes = 50 << 20
	maxChildReply     = 12000
)

// childGrace is how long a finished turn waits for the parent to read it (a wait call in
// progress does) before Covey sends the parent a message about it.
var childGrace = 2 * time.Second

// ChildCounts are a chat's background chats, for the button that lists them.
type ChildCounts struct {
	Total   int `json:"total"`
	Working int `json:"working,omitempty"`
	Waiting int `json:"waiting,omitempty"` // for the owner
}

// What a background chat is doing, in words its parent agent can act on.
const (
	childWorking = "working"
	childWaiting = "waiting_for_owner"
	childDone    = "done"
	childFailed  = "failed"
)

// ChildState is what a listed background chat is doing.
func ChildState(i Info) string {
	switch {
	case i.Status == StatusWaiting || i.SecretWait != nil:
		return childWaiting
	case i.busy() || i.Status == StatusStarting || i.Retrying > 0 || i.QuotaWait > 0 || i.Queued > 0 || i.Background > 0:
		return childWorking
	case i.Status == StatusError:
		return childFailed
	}
	return childDone
}

// childPendingFor bounds how long a sent message counts as work before the turn shows.
const childPendingFor = 2 * time.Minute

// childState is what the background chat is doing, counting a message its agent has yet to start on.
func (s *Session) childState() string {
	ask := s.hasOpenAsk()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ChildState(s.info)
	switch {
	case st != childDone:
		return st
	case ask:
		return childWaiting
	case !s.childPending.IsZero() && time.Since(s.childPending) < childPendingFor:
		return childWorking
	}
	return st
}

// ChildRequest starts a background chat.
type ChildRequest struct {
	Provider string `json:"provider"`
	Prompt   string `json:"prompt"`
	Title    string `json:"title,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	// Account is the sign-in: empty picks the one with the most quota left, "default" is the
	// agent's own login.
	Account string `json:"account,omitempty"`
	// Folder is the parent's folder or one inside it; empty makes a private temporary folder.
	Folder string `json:"folder,omitempty"`
	// Permissions: "same" as the parent chat (default) or "ask".
	Permissions string `json:"permissions,omitempty"`
	// Files are copied from the parent's folder into the private folder.
	Files []string `json:"files,omitempty"`
}

// ChildStatus is what a parent agent learns about its background chat.
type ChildStatus struct {
	ID       string      `json:"chat"`
	Title    string      `json:"title"`
	Agent    string      `json:"agent"`
	Model    string      `json:"model,omitempty"`
	Account  string      `json:"account,omitempty"`
	State    string      `json:"state"` // working, waiting_for_owner, done, failed
	Activity string      `json:"activity,omitempty"`
	Error    string      `json:"error,omitempty"`
	Reply    string      `json:"reply,omitempty"` // its last message once the turn ended
	Folder   string      `json:"folder"`
	Files    []ChildFile `json:"files,omitempty"`
	Hint     string      `json:"hint,omitempty"`
}

// ChildFile is a file in a background chat's private folder.
type ChildFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// ChildAgent is an agent a background chat can run with.
type ChildAgent struct {
	Provider string         `json:"provider"`
	Name     string         `json:"name"`
	Models   []Option       `json:"models,omitempty"`
	Accounts []ChildAccount `json:"accounts,omitempty"`
}

// ChildAccount is one of its sign-ins and how much of its fullest limit is used.
type ChildAccount struct {
	Account     string   `json:"account"`
	UsedPercent *float64 `json:"used_percent,omitempty"` // absent: not known
}

// children returns a chat's background chats, oldest first.
func (m *Manager) children(parent string) []*Session {
	m.mu.Lock()
	var out []*Session
	for _, s := range m.sessions {
		if s.Info().Parent == parent {
			out = append(out, s)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b *Session) int { return cmp.Compare(a.Info().Created, b.Info().Created) })
	return out
}

// Children lists a chat's background chats for the owner.
func (m *Manager) Children(parent string) ([]Info, error) {
	if _, err := m.Get(parent); err != nil {
		return nil, err
	}
	out := []Info{}
	for _, s := range m.children(parent) {
		i := s.Info()
		i.Models, i.Modes, i.Commands = nil, nil, nil
		out = append(out, i)
	}
	return m.labelled(out), nil
}

// child returns background chat id of parent.
func (m *Manager) child(parent, id string) (*Session, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if parent == "" || s.Info().Parent != parent {
		return nil, fmt.Errorf("%w: chat %s is not a background chat of this chat", ErrBadRequest, id)
	}
	return s, nil
}

// StartChild starts a background chat for the agent of chat parent.
func (m *Manager) StartChild(ctx context.Context, parent string, req ChildRequest) (ChildStatus, error) {
	bad := func(format string, a ...any) (ChildStatus, error) {
		return ChildStatus{}, fmt.Errorf("%w: "+format, append([]any{ErrBadRequest}, a...)...)
	}
	ps, err := m.Get(parent)
	if err != nil {
		return ChildStatus{}, err
	}
	pi := ps.Info()
	if pi.Parent != "" {
		return bad("a background chat cannot start more background chats")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return bad("give the first message (message)")
	}
	p, err := m.provider(strings.TrimSpace(req.Provider))
	if err != nil {
		return bad("unknown agent %q; action=options lists the installed ones", req.Provider)
	}
	if req.Permissions != "" && req.Permissions != "same" && req.Permissions != "ask" {
		return bad(`permissions are "same" (as this chat) or "ask"`)
	}
	cwd, err := childFolder(pi.Cwd, req.Folder)
	if err != nil {
		return ChildStatus{}, err
	}
	if cwd != "" && len(req.Files) > 0 {
		return bad("files are only copied into a private folder; a chat in %s can read them there", cwd)
	}
	files, err := childFiles(pi.Cwd, req.Files)
	if err != nil {
		return ChildStatus{}, err
	}
	account := strings.TrimSpace(req.Account)
	switch account {
	case "":
		account = m.freestAccount(ctx, p.ID)
	case "default":
		account = ""
	}
	m.childStart.Lock()
	defer m.childStart.Unlock()
	if n := len(m.children(parent)); n >= maxChildren {
		return bad("this chat already has %d background chats; delete one you no longer need first", n)
	}
	info, err := m.Create(CreateRequest{Provider: p.ID, Cwd: cwd, Quick: cwd == "", Model: req.Model, Effort: req.Effort,
		Mode: m.childMode(pi, p, req.Permissions == "ask"), Title: strings.TrimSpace(req.Title), Prompt: req.Prompt,
		Account: account, Workspace: pi.Workspace, Interaction: pi.Interaction, cpu: pi.CPU, parent: parent, files: files})
	if err != nil {
		return ChildStatus{}, err
	}
	s, err := m.Get(info.ID)
	if err != nil {
		return ChildStatus{}, err
	}
	m.countChildren(parent)
	return m.childStatus(s), nil
}

// childFolder checks a requested folder: the parent's own or one inside it. Empty stays empty.
func childFolder(parent, want string) (string, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return "", nil
	}
	if !filepath.IsAbs(want) {
		want = filepath.Join(parent, want)
	}
	real, err := insideFolder(parent, want)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: %s is not a folder", ErrBadRequest, want)
	}
	return real, nil
}

// insideFolder resolves path and requires it to be dir or inside it, symbolic links followed.
func insideFolder(dir, path string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("%w: this chat's folder is not readable", ErrBadRequest)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%w: %s does not exist", ErrBadRequest, path)
	}
	if rel, err := filepath.Rel(root, real); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s is outside this chat's folder", ErrBadRequest, path)
	}
	return real, nil
}

func childFiles(dir string, files []string) ([]string, error) {
	if len(files) > maxChildFiles {
		return nil, fmt.Errorf("%w: at most %d files", ErrBadRequest, maxChildFiles)
	}
	var out []string
	var size int64
	names := map[string]bool{}
	for _, f := range files {
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		real, err := insideFolder(dir, f)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(real)
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: %s is not a file", ErrBadRequest, f)
		}
		if size += st.Size(); size > maxChildFileBytes {
			return nil, fmt.Errorf("%w: the files are larger than %d MB together", ErrBadRequest, maxChildFileBytes>>20)
		}
		if name := filepath.Base(real); names[name] {
			return nil, fmt.Errorf("%w: two files are named %s", ErrBadRequest, name)
		} else {
			names[name] = true
		}
		out = append(out, real)
	}
	return out, nil
}

// copyChildFiles puts the parent's files into the background chat's new folder.
func copyChildFiles(files []string, dir string) error {
	for _, f := range files {
		if err := copyChildFile(f, filepath.Join(dir, filepath.Base(f))); err != nil {
			return fmt.Errorf("could not copy %s: %w", filepath.Base(f), err)
		}
	}
	return nil
}

func copyChildFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(in, maxChildFileBytes))
	return errors.Join(err, out.Close())
}

// childMode gives a background chat permissions that are never wider than its parent's: full
// access only from full access, the same mode for the same agent, else one that asks.
func (m *Manager) childMode(parent Info, p Provider, ask bool) string {
	mode := firstNonEmpty(parent.Mode, parent.ActiveMode)
	readOnly := mode == "plan" || mode == "read-only"
	if !ask || readOnly {
		if mode == CoveyYOLO || mode != "" && mode == providerYOLO(parent.Provider, m) {
			return firstNonEmpty(p.YOLO, CoveyYOLO)
		}
		if parent.Provider == p.ID && mode != "" {
			return mode
		}
	}
	switch p.Protocol {
	case ProtoClaude:
		if readOnly {
			return "plan"
		}
		return "default"
	case ProtoCodex:
		if readOnly {
			return "read-only"
		}
		return "ask"
	}
	return "" // an ACP agent's own default asks
}

// usedPercent is how full the fullest window that has not reset yet is.
func usedPercent(limits []Limit) (float64, bool) {
	now, used, known := time.Now().Unix(), 0.0, false
	for _, l := range limits {
		known = true
		if l.ResetsAt == 0 || l.ResetsAt > now {
			used = max(used, l.UsedPercent)
		}
	}
	return used, known
}

// childAccounts are the sign-ins of an agent that can work now, most quota left first.
func (m *Manager) childAccounts(ctx context.Context, provider string) []ChildAccount {
	list := m.accountList(ctx)
	quotas := map[string]Quota{}
	for _, q := range m.CachedAccountQuotas(list) {
		quotas[accountKey(q.Provider, q.Account)] = q
	}
	var out []ChildAccount
	for _, a := range list {
		if a.Provider != provider || a.LentTo != "" || a.Empty {
			continue
		}
		if _, busy := m.targetFree(nil, Target{Provider: a.Provider, Account: a.Account}); busy != "" {
			continue
		}
		q, ok := quotas[accountKey(a.Provider, a.Account)]
		if ok && q.SignIn {
			continue
		}
		c := ChildAccount{Account: firstNonEmpty(a.Account, "default")}
		if used, known := usedPercent(q.Limits); ok && known {
			c.UsedPercent = &used
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b ChildAccount) int {
		// One with unknown limits comes after those with room and before nearly full ones.
		val := func(c ChildAccount) float64 {
			if c.UsedPercent == nil {
				return 80
			}
			return *c.UsedPercent
		}
		return cmp.Compare(val(a), val(b))
	})
	return out
}

func (m *Manager) freestAccount(ctx context.Context, provider string) string {
	if list := m.childAccounts(ctx, provider); len(list) > 0 && list[0].Account != "default" {
		return list[0].Account
	}
	return ""
}

// ChildOptions lists the agents, models and sign-ins a background chat can use.
func (m *Manager) ChildOptions(ctx context.Context) []ChildAgent {
	known := m.Known()
	out := []ChildAgent{}
	for _, p := range m.Providers() {
		if p.Available {
			out = append(out, ChildAgent{Provider: p.ID, Name: p.Name, Models: known[p.ID].Models, Accounts: m.childAccounts(ctx, p.ID)})
		}
	}
	return out
}

// childIntro tells a background chat's agent whom it works for.
func (m *Manager) childIntro(i Info) string {
	if i.Parent == "" {
		return ""
	}
	who, title := "another agent", ""
	if p, err := m.Get(i.Parent); err == nil {
		who, title = p.Info().ProviderName, p.Info().Title
	}
	return fmt.Sprintf("[Covey: this is a background chat. %s started it from the chat %q and reads your last message of each turn, so put your whole answer there. "+
		"Do not claim or take over the project lock, and leave commits, releases and deploys to that chat unless its message asks for them.]\n\n", who, title)
}

func (m *Manager) childStatus(s *Session) ChildStatus {
	i := s.Info()
	st := ChildStatus{ID: i.ID, Title: i.Title, Agent: i.ProviderName, Model: firstNonEmpty(i.ResolvedModel, i.Model),
		Account: m.accountLabel(i), State: s.childState(), Folder: i.Cwd}
	switch st.State {
	case childWorking:
		st.Activity = i.Activity
	case childWaiting:
		st.Hint = "It asked the owner something and goes on when they answer."
	default:
		st.Error, st.Reply = i.Error, s.lastReply()
		if i.Quick {
			if st.Files = listChildFiles(i.Cwd); len(st.Files) > 0 {
				st.Hint = "The folder is temporary and goes away with this chat: copy the files you need."
			}
		}
	}
	return st
}

// lastReply is the agent's last message since the newest prompt.
func (s *Session) lastReply() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.items) - 1; i >= 0; i-- {
		switch it := s.items[i]; {
		case it.Kind == KindUser:
			return ""
		case it.Kind == KindText && it.Parent == "" && strings.TrimSpace(it.Text) != "":
			return clipN(it.Text, maxChildReply)
		}
	}
	return ""
}

func listChildFiles(dir string) []ChildFile {
	var out []ChildFile
	seen := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if seen++; seen > 2000 || len(out) >= 50 {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Mode().IsRegular() {
			out = append(out, ChildFile{Path: p, Size: fi.Size()})
		}
		return nil
	})
	return out
}

// ReadChild returns a background chat's state for its parent, waiting up to wait for the turn
// to end or to need the owner.
func (m *Manager) ReadChild(ctx context.Context, parent, id string, wait time.Duration) (ChildStatus, error) {
	deadline := time.Now().Add(min(wait, askMaxWait))
	for {
		s, err := m.child(parent, id)
		if err != nil {
			return ChildStatus{}, err
		}
		st := m.childStatus(s)
		if st.State != childWorking {
			s.takeChildNews()
			return st, nil
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			st.Hint = "Still working. Go on with other work or end your turn: Covey sends this chat a message when it is done."
			return st, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// TellChild sends the parent agent's message to its background chat.
func (m *Manager) TellChild(parent, id, text string) (ChildStatus, error) {
	s, err := m.child(parent, id)
	if err != nil {
		return ChildStatus{}, err
	}
	s.takeChildNews()
	s.mu.Lock()
	s.childPending, s.childHush = time.Now(), false
	s.mu.Unlock()
	if err := m.prompt(s, strings.TrimSpace(text), nil, false, false); err != nil {
		return ChildStatus{}, err
	}
	return m.childStatus(s), nil
}

// StopChild stops a background chat's turn for its parent, which needs no message about it.
func (m *Manager) StopChild(parent, id string) (ChildStatus, error) {
	s, err := m.child(parent, id)
	if err != nil {
		return ChildStatus{}, err
	}
	if st := s.childState(); st == childWorking || st == childWaiting {
		s.mu.Lock()
		s.childHush = true
		s.mu.Unlock()
	}
	err = m.StopAll(id)
	return m.childStatus(s), err
}

// KeepChild makes a background chat a normal one: it joins the chat list and no longer
// reports to or goes away with the chat that started it.
func (m *Manager) KeepChild(id string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	parent := s.Info().Parent
	if parent == "" {
		return s.Info(), nil
	}
	s.update(func(i *Info) {
		i.Parent, i.RequestScope = "", ""
		i.ProjectSettings = projectChatDir(*i) != ""
		i.Requests = m.requestCounts(requestScope(*i))
	})
	m.countChildren(parent)
	return s.Info(), nil
}

// takeChildNews marks the last finished turn as read by the parent; false when it was already.
func (s *Session) takeChildNews() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.childNews
	s.childNews = false
	return was
}

// childChanged follows a background chat from one state to the next: it updates the parent's
// counts and, when a turn ended, tells the parent agent unless it reads the result itself.
func (m *Manager) childChanged(s *Session, before, now string) {
	m.countChildren(s.Info().Parent)
	if before != childWorking && before != childWaiting || now != childDone && now != childFailed || s.childState() == childWorking {
		return
	}
	s.mu.Lock()
	s.childNews = !s.childHush
	s.childHush = false
	s.mu.Unlock()
	time.Sleep(childGrace)
	i := s.Info()
	// A retry, a queued message or a question may have followed at once.
	if st := s.childState(); i.Parent == "" || st == childWorking || st == childWaiting || m.stopping.Load() || !s.takeChildNews() {
		return
	}
	if _, err := m.Get(i.ID); err != nil {
		return // deleted
	}
	parent, err := m.Get(i.Parent)
	if err != nil {
		return
	}
	what := "finished its turn"
	if now == childFailed {
		what = "stopped with an error"
	}
	msg := fmt.Sprintf("[Covey: your background chat %q (%s) %s. Read it with the covey MCP tool background_chat: action=read, chat=%s.]",
		clipN(i.Title, 80), i.ProviderName, what, i.ID)
	if err := m.prompt(parent, msg, nil, false, false); err != nil {
		parent.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: fmt.Sprintf("Background chat “%s” %s, but the agent could not be told: %v", i.Title, what, err)})
	}
}

// countChildren refreshes the counts on the button of chat parent.
func (m *Manager) countChildren(parent string) {
	m.childCount.Lock()
	defer m.childCount.Unlock()
	p, err := m.Get(parent)
	if err != nil {
		return
	}
	var c *ChildCounts
	for _, s := range m.children(parent) {
		if c == nil {
			c = &ChildCounts{}
		}
		c.Total++
		switch s.childState() {
		case childWorking:
			c.Working++
		case childWaiting:
			c.Waiting++
		}
	}
	old := p.Info().Children
	if old == c || old != nil && c != nil && *old == *c {
		return
	}
	p.updateQuiet(func(i *Info) { i.Children = c })
}

// adoptChildren moves background chats to the chat that continues their parent's work.
func (m *Manager) adoptChildren(from, to string) {
	list := m.children(from)
	for _, s := range list {
		s.updateQuiet(func(i *Info) { i.Parent = to })
	}
	if len(list) > 0 {
		m.countChildren(from)
		m.countChildren(to)
	}
}

// settleChildren runs once the saved chats are loaded: counts are fresh, and a background chat
// whose parent is gone shows in the chat list instead of staying hidden for good.
func (m *Manager) settleChildren() {
	m.mu.Lock()
	parents := map[string]bool{}
	var orphans []*Session
	for _, s := range m.sessions {
		if p := s.Info().Parent; p != "" {
			if m.sessions[p] == nil {
				orphans = append(orphans, s)
			}
		}
		if s.Info().Children != nil {
			parents[s.info.ID] = true
		}
	}
	for _, s := range m.sessions {
		if p := s.Info().Parent; p != "" {
			parents[p] = true
		}
	}
	m.mu.Unlock()
	for _, s := range orphans {
		s.updateQuiet(func(i *Info) { i.Parent = "" })
	}
	for p := range parents {
		m.countChildren(p)
	}
}

// dropOldChildren removes background chats nobody used for childKeep.
func (m *Manager) dropOldChildren(now time.Time) {
	m.mu.Lock()
	var old []Info
	for _, s := range m.sessions {
		if i := s.Info(); i.Parent != "" && now.Sub(time.UnixMilli(i.Updated)) > childKeep {
			old = append(old, i)
		}
	}
	m.mu.Unlock()
	for _, i := range old {
		if st := ChildState(i); st == childDone || st == childFailed {
			_ = m.Delete(i.ID)
		}
	}
}

// listed leaves out the background chats, which their parent chat shows.
func listed(list []Info) []Info {
	return slices.DeleteFunc(list, func(i Info) bool { return i.Parent != "" })
}

func (m *Manager) childRoutes(mux *http.ServeMux) {
	local := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly) // for the agent on this device
			return false
		}
		return true
	}
	base := Prefix + "/sessions/{id}/children"
	mux.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
		list, err := m.Children(r.PathValue("id"))
		reply(w, list, err)
	})
	mux.HandleFunc("GET "+Prefix+"/child-options", func(w http.ResponseWriter, r *http.Request) {
		send(w, m.ChildOptions(r.Context()))
	})
	mux.HandleFunc("POST "+base, func(w http.ResponseWriter, r *http.Request) {
		var req ChildRequest
		if !local(w, r) || !decode(w, r, &req) {
			return
		}
		st, err := m.StartChild(r.Context(), r.PathValue("id"), req)
		reply(w, st, err)
	})
	mux.HandleFunc("GET "+base+"/{child}", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		st, err := m.ReadChild(r.Context(), r.PathValue("id"), r.PathValue("child"), time.Duration(max(wait, 0))*time.Second)
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+base+"/{child}/prompt", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
		}
		if !local(w, r) || !decode(w, r, &req) {
			return
		}
		st, err := m.TellChild(r.PathValue("id"), r.PathValue("child"), req.Text)
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+base+"/{child}/stop", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		st, err := m.StopChild(r.PathValue("id"), r.PathValue("child"))
		reply(w, st, err)
	})
	mux.HandleFunc("DELETE "+base+"/{child}", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		_, err := m.child(r.PathValue("id"), r.PathValue("child"))
		if err == nil {
			err = m.Delete(r.PathValue("child"))
		}
		reply(w, map[string]string{"status": "deleted"}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/keep", func(w http.ResponseWriter, r *http.Request) {
		info, err := m.KeepChild(r.PathValue("id"))
		reply(w, info, err)
	})
}
