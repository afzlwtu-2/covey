// Chat automation: attended/unattended answers (like ~/.agent-mode), loop mode that sends "continue" once a turn and its background work end, failover to the next account or agent at a usage limit, messages queued or steered into a running turn, and slash commands.
package agentchat

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Interaction modes, as in ~/.agent-mode.
const (
	ModeAttended   = "attended"
	ModeUnattended = "unattended"
)

// LoopDoneFile is the file an agent creates in its folder when loop mode has nothing left to do.
const LoopDoneFile = ".covey-loop-done"

// Loop limits.
var (
	loopDelay     = 3 * time.Second
	loopQuietMax  = 3  // loop turns in a row without a tool call
	loopBurstMax  = 30 // continues within loopBurstSpan
	loopBurstSpan = 10 * time.Minute
)

// DeviceMode is the interaction mode chats follow by default: the settings' override, else
// ~/.agent-mode (missing or invalid means unattended, like the terminal workflow).
func (m *Manager) DeviceMode() (mode, source string) {
	if s := m.Settings().Interaction; s != "" {
		return s, "settings"
	}
	m.modeMu.Lock()
	defer m.modeMu.Unlock()
	if time.Since(m.modeAt) < 10*time.Second && m.modeVal != "" {
		return m.modeVal, "file"
	}
	mode = ModeUnattended
	if b, err := os.ReadFile(m.modeFile()); err == nil {
		if v := strings.TrimSpace(string(b)); v == ModeAttended || v == ModeUnattended {
			mode = v
		}
	}
	m.modeVal, m.modeAt = mode, time.Now()
	return mode, "file"
}

func (m *Manager) modeFile() string {
	return filepath.Join(envValue(m.Launcher.environ(), "HOME"), ".agent-mode")
}

// SetDeviceMode writes ~/.agent-mode, which terminal agents read too.
func (m *Manager) SetDeviceMode(mode string) error {
	if mode != ModeAttended && mode != ModeUnattended {
		return fmt.Errorf("%w: mode is attended or unattended", ErrBadRequest)
	}
	if err := writeAtomic(m.modeFile(), []byte(mode+"\n")); err != nil {
		return err
	}
	m.modeMu.Lock()
	m.modeVal, m.modeAt = mode, time.Now()
	m.modeMu.Unlock()
	return nil
}

func (m *Manager) interaction(info Info) string {
	if info.Interaction == ModeAttended || info.Interaction == ModeUnattended {
		return info.Interaction
	}
	mode, _ := m.DeviceMode()
	return mode
}

func (m *Manager) answerAfter() time.Duration {
	if n := m.Settings().AnswerAfter; n > 0 {
		return time.Duration(n) * time.Second
	}
	return 120 * time.Second
}

// autoAnswer applies the interaction mode to a question: unattended answers at once with the
// recommended option, attended waits answerAfter for the owner first. Permissions are never
// answered by a timeout; only YOLO approves them.
func (m *Manager) autoAnswer(s *Session, it Item) {
	if it.Request == nil || it.Request.Kind != RequestQuestion || len(it.Request.Questions) == 0 {
		return
	}
	info := s.Info()
	mode := m.interaction(info)
	delay := time.Duration(0)
	if mode == ModeAttended {
		delay = m.answerAfter()
	}
	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		cur, ok := s.item(it.ID)
		if !ok || cur.Request == nil || cur.Request.State != "open" {
			return
		}
		a := defaultAnswer(*cur.Request, mode, delay)
		a.Request = it.ID
		if err := m.Answer(info.ID, a); err != nil {
			return
		}
		why := "the owner is away (unattended)"
		if delay > 0 {
			why = fmt.Sprintf("no answer within %s (attended)", delay.Round(time.Second))
		}
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Covey answered for you: " + why})
	}()
}

// defaultAnswer picks each question's recommended option (or the first one) and tells the agent
// the choice was automatic, so it records the decision.
func defaultAnswer(r Request, mode string, waited time.Duration) Answer {
	note := " (chosen by Covey: the owner is unattended; record this decision)"
	if waited > 0 {
		note = fmt.Sprintf(" (chosen by Covey after %s without an answer; record this decision)", waited.Round(time.Second))
	}
	a := Answer{Answers: map[string][]string{}}
	for _, q := range r.Questions {
		pick := ""
		for _, o := range q.Options {
			if strings.Contains(strings.ToLower(o.Label), "recommended") {
				pick = o.Label
				break
			}
		}
		if pick == "" && len(q.Options) > 0 {
			pick = q.Options[0].Label
		}
		if pick == "" {
			a.Answers[q.ID] = []string{"No answer from the owner: use your best judgment" + note}
			continue
		}
		a.Answers[q.ID] = []string{pick + note}
	}
	return a
}

// --- messages during a turn ---

// steerer is implemented by drivers that accept a message while a turn runs.
type steerer interface {
	steer(ctx context.Context, text string) error
}

// commander is implemented by drivers that run some slash commands themselves.
type commander interface {
	// command runs /name; handled is false when the agent should get the text as a prompt.
	command(ctx context.Context, name, args string) (handled bool, err error)
}

// busy reports whether a turn is running.
func (i Info) busy() bool {
	return i.Status == StatusWorking || i.Status == StatusWaiting
}

// sendLive delivers a message while a turn runs: steered into it where the agent allows,
// otherwise queued for the end of the turn.
func (m *Manager) sendLive(s *Session, text string) {
	d := s.driver()
	if st, ok := d.(steerer); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := st.steer(ctx, text); err == nil {
			return
		}
	}
	s.mu.Lock()
	s.queue = append(s.queue, text)
	n := len(s.queue)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
}

// sendQueued sends messages that waited for the turn to end, as one prompt.
func (m *Manager) sendQueued(s *Session) bool {
	s.mu.Lock()
	q := s.queue
	s.queue = nil
	s.mu.Unlock()
	if len(q) == 0 {
		return false
	}
	s.update(func(i *Info) { i.Queued = 0 })
	go m.deliver(s, strings.Join(q, "\n\n"))
	return true
}

// deliver starts a turn with text (the user item is already shown).
func (m *Manager) deliver(s *Session, text string) {
	if err := m.ensureLive(s); err != nil {
		return
	}
	d := s.driver()
	if d == nil {
		return
	}
	s.setStatus(StatusWorking, "Thinking")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if name, args, ok := slashCommand(text); ok {
		if c, ok := d.(commander); ok {
			handled, err := c.command(ctx, name, args)
			if err != nil {
				s.fail(err)
				return
			}
			if handled {
				return
			}
		}
	}
	if err := d.prompt(ctx, text); err != nil {
		s.fail(err)
	}
}

func slashCommand(text string) (name, args string, ok bool) {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "/") || strings.HasPrefix(t, "//") || strings.ContainsAny(strings.SplitN(t, " ", 2)[0], "\n") {
		return "", "", false
	}
	name, args, _ = strings.Cut(t[1:], " ")
	if name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return name, strings.TrimSpace(args), true
}

// --- loop mode and failover ---

var limitRE = regexp.MustCompile(`(?i)(usage limit|rate[ _-]?limit|quota|limit (reached|exceeded|hit)|hit your limit|exhausted|too many requests|\b429\b|out of credits|weekly limit|5-hour limit|resets? (at|in) )`)

// isLimitError reports whether an error says the account ran out of usage.
func isLimitError(text string) bool { return text != "" && limitRE.MatchString(text) }

var doneRE = regexp.MustCompile(`(?i)(nothing (left|more|else|further) to (do|continue|work on)|no (remaining|further|more|pending) (work|tasks?|steps?)|all (tasks|work|items) (are )?(done|complete|completed|finished)|there is nothing to continue|task is (fully )?complete)`)

// limitFull reports a 5-hour or weekly window at its limit.
func limitFull(limits []Limit) (Limit, bool) {
	for _, l := range limits {
		if (strings.HasPrefix(l.Window, "5h") || strings.HasPrefix(l.Window, "week")) && l.UsedPercent >= 99 {
			return l, true
		}
	}
	return Limit{}, false
}

// turnStats describes the turn that just ended: tool calls and the last reply.
func (s *Session) turnStats() (tools int, last string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.items) - 1; i >= 0; i-- {
		it := s.items[i]
		if it.Kind == KindUser {
			break
		}
		if it.Kind == KindTool && it.Parent == "" {
			tools++
		}
		if it.Kind == KindText && last == "" {
			last = it.Text
		}
	}
	return tools, last
}

// afterTurn runs loop mode and failover once a turn ends. It returns true when it started
// something (a queued message, a continue or a failover).
func (m *Manager) afterTurn(s *Session, errText string) {
	if m.sendQueued(s) {
		return
	}
	info := s.Info()
	if isLimitError(errText) {
		m.limitReached(s, errText)
		return
	}
	if !info.Loop {
		return
	}
	s.mu.Lock()
	cancelled := s.cancelled
	s.cancelled = false
	s.mu.Unlock()
	switch {
	case cancelled:
		m.pauseLoop(s, "You stopped the turn.", false)
		return
	case errText != "":
		m.pauseLoop(s, "The turn failed: "+clipN(errText, 200), true)
		return
	}
	if reason, ok := m.loopDone(s); ok {
		m.pauseLoop(s, reason, true)
		return
	}
	go m.loopContinue(s)
}

// loopDone checks whether the agent said there is nothing left: the marker file, a "nothing
// left to do" reply, or several turns in a row without a tool call.
func (m *Manager) loopDone(s *Session) (string, bool) {
	info := s.Info()
	marker := filepath.Join(info.Cwd, LoopDoneFile)
	if b, err := os.ReadFile(marker); err == nil {
		_ = os.Remove(marker)
		reason := strings.TrimSpace(string(b))
		if reason == "" {
			reason = "The agent reported nothing left to do."
		}
		return "Nothing left to continue: " + clipN(reason, 300), true
	}
	tools, last := s.turnStats()
	s.mu.Lock()
	if tools == 0 {
		s.loopQuiet++
	} else {
		s.loopQuiet = 0
	}
	quiet := s.loopQuiet
	s.mu.Unlock()
	if tools == 0 && doneRE.MatchString(last) {
		return "Nothing left to continue: " + clipN(firstLine(last), 200), true
	}
	if quiet >= loopQuietMax {
		return fmt.Sprintf("Nothing left to continue: %d turns in a row did no work.", quiet), true
	}
	return "", false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// loopContinue waits for background work to finish, then sends "continue".
func (m *Manager) loopContinue(s *Session) {
	s.mu.Lock()
	if s.loopPending {
		s.mu.Unlock()
		return
	}
	s.loopPending = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.loopPending = false
		s.mu.Unlock()
	}()
	idleSince := time.Time{}
	for {
		time.Sleep(time.Second)
		info := s.Info()
		if !info.Loop || info.busy() || info.Status == StatusError {
			return
		}
		if _, err := m.Get(info.ID); err != nil {
			return
		}
		if info.Background > 0 || s.openRequests() > 0 {
			idleSince = time.Time{}
			if info.Activity == "" {
				s.update(func(i *Info) { i.Activity = "Loop: waiting for background work" })
			}
			continue
		}
		if idleSince.IsZero() {
			idleSince = time.Now()
		}
		if time.Since(idleSince) >= loopDelay {
			break
		}
	}
	info := s.Info()
	if l, full := limitFull(info.Limits); full {
		m.limitReached(s, fmt.Sprintf("%s limit reached (%.0f%% used)", l.Window, l.UsedPercent))
		return
	}
	now := time.Now()
	s.mu.Lock()
	var recent []time.Time
	for _, t := range s.loopTimes {
		if now.Sub(t) < loopBurstSpan {
			recent = append(recent, t)
		}
	}
	s.loopTimes = append(recent, now)
	burst := len(s.loopTimes)
	first := s.loopSent == 0
	s.loopSent++
	s.mu.Unlock()
	if burst > loopBurstMax {
		m.pauseLoop(s, fmt.Sprintf("Loop paused: %d continues in %s.", burst-1, loopBurstSpan), true)
		return
	}
	text := "continue"
	if first {
		text += "\n\n(Covey loop mode: you get \"continue\" after each turn once background work ends. When nothing is left to do, create the file " +
			LoopDoneFile + " in the working folder with a one-line reason and stop.)"
	}
	_ = m.Prompt(info.ID, text)
}

// pauseLoop turns loop mode off and tells the owner why.
func (m *Manager) pauseLoop(s *Session, reason string, alert bool) {
	s.update(func(i *Info) { i.Loop, i.LoopNote = false, reason })
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Loop stopped. " + reason})
	if alert {
		info := s.Info()
		m.notify(Notice{Kind: NoticeLoop, Title: info.ProviderName + ": " + info.Title, Body: reason, Chat: &info})
	}
}

// limitReached handles a usage limit: failover when the chat allows it, otherwise stop the loop.
func (m *Manager) limitReached(s *Session, why string) {
	info := s.Info()
	if !info.Failover {
		if info.Loop {
			m.pauseLoop(s, "Usage limit reached: "+clipN(why, 200), true)
		} else {
			m.notify(Notice{Kind: NoticeLoop, Title: info.ProviderName + ": usage limit reached", Body: clipN(why, 200), Chat: &info})
		}
		return
	}
	next, err := m.failover(s, why)
	if err != nil {
		m.pauseLoop(s, "Usage limit reached and no other account or agent is free: "+err.Error(), true)
		return
	}
	m.notify(Notice{Kind: NoticeFailover, Title: info.ProviderName + " hit its limit",
		Body: "Continuing with " + next.ProviderName + accountSuffix(next.Account) + ": " + info.Title, Chat: &next})
}

func accountSuffix(a string) string {
	if a == "" {
		return ""
	}
	return " (" + a + ")"
}

// failoverOrder is where work goes after the current account: the settings' order, else the
// same agent's other accounts and then the other agents.
func (m *Manager) failoverOrder(cur Info) []Target {
	if list := m.Settings().Failover; len(list) > 0 {
		return list
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	accts := m.accountList(ctx)
	var out []Target
	for _, a := range accts {
		if a.Provider == cur.Provider {
			out = append(out, Target{Provider: a.Provider, Account: a.Account})
		}
	}
	for _, id := range []string{"claude", "codex", "agy", "qwen", "gemini", "opencode"} {
		if id == cur.Provider {
			continue
		}
		for _, a := range accts {
			if a.Provider == id {
				out = append(out, Target{Provider: a.Provider, Account: a.Account})
			}
		}
		if p, err := m.provider(id); err == nil && len(p.Command) > 0 && m.Launcher.lookPath(p.Command[0]) != "" {
			found := false
			for _, t := range out {
				found = found || t.Provider == id
			}
			if !found {
				out = append(out, Target{Provider: id})
			}
		}
	}
	return out
}

// failover stops this chat and continues its work in a new chat on the next free target.
func (m *Manager) failover(s *Session, why string) (Info, error) {
	cur := s.Info()
	var reasons []string
	for _, t := range m.failoverOrder(cur) {
		if t.Provider == cur.Provider && t.Account == cur.Account {
			continue
		}
		p, err := m.provider(t.Provider)
		if err != nil || len(p.Command) == 0 || m.Launcher.lookPath(p.Command[0]) == "" {
			continue
		}
		m.quotaMu.Lock()
		q, ok := m.quotas[accountKey(t.Provider, t.Account)]
		if !ok && t.Account == "" {
			q, ok = m.quotas[t.Provider]
		}
		m.quotaMu.Unlock()
		if ok {
			if l, full := limitFull(q.Limits); full {
				reasons = append(reasons, p.Name+accountSuffix(t.Account)+" "+l.Window+" full")
				continue
			}
		}
		if p.ID == "agy" && t.Account != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			active := m.agyActive(ctx)
			cancel()
			if active != t.Account && m.agyBusy() != "" {
				reasons = append(reasons, "Antigravity is busy on another account")
				continue
			}
		}
		mode := ""
		if cur.Mode == CoveyYOLO || (cur.Mode != "" && cur.Mode == providerYOLO(cur.Provider, m)) {
			mode = firstNonEmpty(p.YOLO, CoveyYOLO)
		}
		// The old agent must be gone before the new one takes over its lock.
		s.stopDriver()
		prompt := "continue\n\n(Covey failover: the previous agent, " + cur.ProviderName + accountSuffix(cur.Account) +
			", stopped at its usage limit (" + clipN(why, 160) + "). Its work is in this folder; take over from the project's lock file, PROGRESS.md or handoff and continue.)"
		next, err := m.Create(CreateRequest{Provider: t.Provider, Account: t.Account, Cwd: cur.Cwd, Model: t.Model, Effort: t.Effort,
			Mode: mode, Title: cur.Title, Prompt: prompt, Loop: cur.Loop, Interaction: cur.Interaction, Failover: true,
			Group: cur.Group, from: cur.ID})
		if err != nil {
			reasons = append(reasons, p.Name+": "+err.Error())
			continue
		}
		s.update(func(i *Info) { i.Next, i.Loop = next.ID, false })
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Usage limit reached. The work continues with " + next.ProviderName + accountSuffix(t.Account) + " in a new chat."})
		return next, nil
	}
	if len(reasons) == 0 {
		return Info{}, fmt.Errorf("no other agent is installed")
	}
	return Info{}, fmt.Errorf("%s", strings.Join(reasons, "; "))
}

func providerYOLO(id string, m *Manager) string {
	if p, err := m.provider(id); err == nil {
		return p.YOLO
	}
	return ""
}

// makeWorktree adds a git worktree of the repository at dir on a new branch covey/<id>, next to
// the repository (<repo>.covey/<id>), for an agent that works in parallel with others.
func makeWorktree(dir, id string) (string, error) {
	top, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("%w: %s is not in a git repository, so it cannot get a worktree", ErrBadRequest, dir)
	}
	root := strings.TrimSpace(string(top))
	rel, _ := filepath.Rel(root, dir)
	path := filepath.Join(filepath.Dir(root), filepath.Base(root)+".covey", id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	out, err := exec.Command("git", "-C", root, "worktree", "add", "-b", "covey/"+id, path).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git worktree add failed: %s", lastLines(string(out), 3))
	}
	if rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
		path = filepath.Join(path, rel)
	}
	return path, nil
}

// AlertAgent names a chat request in a notification ("chat:<chat>:<request prefix>", at most
// 48 characters), so the notification's buttons and reply can answer it.
func AlertAgent(chat, request string) string {
	return "chat:" + chat + ":" + request[:min(len(request), 48-len("chat:")-len(chat)-1)]
}

// AlertOptions are a request's notification buttons, keyed 1–9: a permission's choices, or
// the options of a single question.
func AlertOptions(choices []Choice, questions []Question) []string {
	var out []string
	for _, c := range choices {
		out = append(out, c.Label)
	}
	if len(choices) == 0 && len(questions) == 1 && !questions[0].Multi {
		for _, o := range questions[0].Options {
			out = append(out, o.Label)
		}
	}
	if len(out) > 9 {
		out = out[:9]
	}
	return out
}

// AlertAnswer answers a chat request from a notification button (option "1"–"9") or reply (text).
func (m *Manager) AlertAnswer(agent, option, text string) error {
	rest, ok := strings.CutPrefix(agent, "chat:")
	chat, prefix, ok2 := strings.Cut(rest, ":")
	if !ok || !ok2 || chat == "" || prefix == "" {
		return fmt.Errorf("%w: not a chat request", ErrBadRequest)
	}
	s, err := m.Get(chat)
	if err != nil {
		return err
	}
	var it *Item
	s.mu.Lock()
	for _, x := range s.items {
		if x.Request != nil && x.Request.State == "open" && strings.HasPrefix(x.ID, prefix) {
			c := cloneItem(*x)
			it = &c
		}
	}
	s.mu.Unlock()
	if it == nil {
		return fmt.Errorf("%w: that question was already answered", ErrBadRequest)
	}
	r := it.Request
	a := Answer{Request: it.ID}
	n := 0
	if len(option) == 1 && option[0] >= '1' && option[0] <= '9' {
		n = int(option[0] - '0')
	}
	switch {
	case n > 0 && n <= len(r.Choices):
		a.Choice = r.Choices[n-1].ID
	case n > 0 && len(r.Choices) == 0 && len(r.Questions) == 1 && n <= len(r.Questions[0].Options):
		a.Answers = map[string][]string{r.Questions[0].ID: {r.Questions[0].Options[n-1].Label}}
	case strings.TrimSpace(text) != "":
		a.Text = strings.TrimSpace(text)
		if r.Kind == RequestPermission {
			// A typed reply to a permission declines it with that reason.
			for _, c := range r.Choices {
				if c.Kind == "deny" {
					a.Choice = c.ID
				}
			}
			if a.Choice == "" {
				return fmt.Errorf("%w: this request has no decline choice", ErrBadRequest)
			}
		} else if len(r.Questions) > 0 {
			a.Answers = map[string][]string{r.Questions[0].ID: {a.Text}}
		}
	default:
		return fmt.Errorf("%w: no such answer", ErrBadRequest)
	}
	return m.Answer(chat, a)
}
