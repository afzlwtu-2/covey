// Chat automation: attended/unattended answers (like ~/.agent-mode), loop mode that sends "continue" once a turn and its background work end, failover to the next account or agent at a usage limit, messages queued or steered into a running turn, and slash commands.
package agentchat

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Interaction modes, as in ~/.agent-mode.
const (
	ModeAttended   = "attended"
	ModeUnattended = "unattended"
)

// LoopDoneFile is the file an agent creates in its folder when loop mode has nothing left to do.
const LoopDoneFile = ".covey-loop-done"

// LoopDoneWord starts a reply line ("LOOP-DONE: why") with which an agent says loop mode has
// nothing left to do.
const LoopDoneWord = "LOOP-DONE"

// How the owner hears that a loop stopped by itself.
const (
	LoopAlertRing   = "ring"   // the alert tone repeats until the notification is seen
	LoopAlertNotify = "notify" // one ordinary alert
)

// maxRetryLimit bounds a chat's automatic retries.
const maxRetryLimit = 20

var loopWordRE = regexp.MustCompile(`(?m)^[\s*_>` + "`" + `]*` + LoopDoneWord + `\b[\s*_` + "`" + `:.-]*(.*)$`)

// checkLoopSettings validates loop and retry settings (nil: unchanged).
func checkLoopSettings(prompt, alert *string, retry *int, retryAlert *string) error {
	if prompt != nil && len(*prompt) > 2000 {
		return fmt.Errorf("%w: the loop message is at most 2000 characters", ErrBadRequest)
	}
	if alert != nil && *alert != "" && *alert != LoopAlertRing && *alert != LoopAlertNotify {
		return fmt.Errorf("%w: loop_alert is ring, notify or empty", ErrBadRequest)
	}
	if retryAlert != nil && *retryAlert != "" && *retryAlert != LoopAlertRing && *retryAlert != LoopAlertNotify {
		return fmt.Errorf("%w: retry_alert is ring, notify or empty", ErrBadRequest)
	}
	if retry != nil && (*retry < 0 || *retry > maxRetryLimit) {
		return fmt.Errorf("%w: retry_limit is 0 to %d", ErrBadRequest, maxRetryLimit)
	}
	return nil
}

// Loop limits.
const (
	loopDelay     = 3 * time.Second
	loopQuietMax  = 3  // loop turns in a row without a tool call
	loopBurstMax  = 30 // continues within loopBurstSpan
	loopBurstSpan = 10 * time.Minute
)

// DeviceMode is the interaction mode chats and agents follow by default: the device mode in
// Covey's chat settings (Agents → settings), else a legacy ~/.agent-mode not imported yet,
// else unattended. Agents read it with `covey mode` or the Covey MCP's session_status.
func (m *Manager) DeviceMode() (mode, source string) {
	if s := m.Settings().Interaction; s != "" {
		return s, "settings"
	}
	m.modeMu.Lock()
	defer m.modeMu.Unlock()
	if time.Since(m.modeAt) < 10*time.Second && m.modeVal != "" {
		return m.modeVal, m.modeSrc
	}
	mode, source = ModeUnattended, "default"
	if v, ok := readModeFile(m.modeFile()); ok {
		mode, source = v, "file"
	}
	m.modeVal, m.modeSrc, m.modeAt = mode, source, time.Now()
	return mode, source
}

func readModeFile(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	if v := strings.TrimSpace(string(b)); v == ModeAttended || v == ModeUnattended {
		return v, true
	}
	return "", false
}

func (m *Manager) modeFile() string {
	return filepath.Join(envValue(m.Launcher.environ(), "HOME"), ".agent-mode")
}

// SetDeviceMode stores the device's interaction mode in Covey's settings.
func (m *Manager) SetDeviceMode(mode string) error {
	if mode != ModeAttended && mode != ModeUnattended {
		return fmt.Errorf("%w: mode is attended or unattended", ErrBadRequest)
	}
	set := m.Settings()
	set.Interaction = mode
	if err := m.SaveSettings(set); err != nil {
		return err
	}
	m.modeMu.Lock()
	m.modeVal, m.modeSrc, m.modeAt = mode, "settings", time.Now()
	m.modeMu.Unlock()
	return nil
}

// importModeFile moves a legacy ~/.agent-mode into Covey's settings once: its value becomes
// the device mode (unless the settings already name one) and the file moves to the Agent Hub's
// .rollback folder, so nothing reads two places any more.
func (m *Manager) importModeFile() {
	path := m.modeFile()
	v, ok := readModeFile(path)
	if _, err := os.Stat(path); err != nil {
		return
	}
	set := m.Settings()
	if set.Interaction == "" && ok {
		set.Interaction = v
		if m.SaveSettings(set) != nil {
			return
		}
	}
	dir := filepath.Join(m.hubPlaces().home, ".afzl-covey", ".rollback", "agent-mode-"+time.Now().UTC().Format("20060102T150405Z"))
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = os.Rename(path, filepath.Join(dir, ".agent-mode"))
	m.modeMu.Lock()
	m.modeAt = time.Time{}
	m.modeMu.Unlock()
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
// recommended option, attended waits answerAfter for the owner first, unless they start to
// answer (OwnerTyping), which stops the timer. Permissions are never
// answered by a timeout; only YOLO approves them.
func (m *Manager) autoAnswer(s *Session, it Item) {
	if it.Request == nil || it.Request.requireOwner {
		return
	}
	info := s.Info()
	mode := m.interaction(info)
	permissions := firstNonEmpty(info.ActiveMode, info.Mode)
	if it.Request.Kind == RequestPermission && permissions != "" && permissions == providerYOLO(info.Provider, m) {
		// The agent's YOLO asked anyway (a safety check) while the owner is attended: answer
		// like the unattended case once the owner has had answerAfter to decide.
		go func() {
			time.Sleep(m.answerAfter())
			if cur, ok := s.item(it.ID); ok && cur.Request != nil && cur.Request.State == "open" {
				m.permitNow(s, cur, fmt.Sprintf("no answer within %s", m.answerAfter().Round(time.Second)))
			}
		}()
		return
	}
	if it.Request.Kind != RequestQuestion || len(it.Request.Questions) == 0 {
		return
	}
	delay := time.Duration(0)
	if mode == ModeAttended {
		delay = m.answerAfter()
	}
	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		cur, ok := s.item(it.ID)
		if !ok || cur.Request == nil || cur.Request.State != "open" || cur.Request.AnswerHeld {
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

// answerDeadline is when autoAnswer answers this request for the owner (0: it does not wait).
func (m *Manager) answerDeadline(r *Request, mode string) int64 {
	if r.requireOwner || r.Kind != RequestQuestion || len(r.Questions) == 0 || mode != ModeAttended {
		return 0
	}
	return time.Now().Add(m.answerAfter()).UnixMilli()
}

// OwnerTyping records that the owner started answering in chat id (typing in the composer or
// the question card, or picking an option): the timers of its open questions stop for good, so
// Covey never answers for someone who is there.
func (m *Manager) OwnerTyping(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	var open []string
	for _, it := range s.items {
		if r := it.Request; r != nil && r.State == "open" && r.AnswerAt > 0 {
			open = append(open, it.ID)
		}
	}
	s.mu.Unlock()
	for _, item := range open {
		s.modify(item, func(it *Item) {
			if it.Request.State == "open" {
				it.Request.AnswerAt, it.Request.AnswerHeld = 0, true
			}
		})
	}
	return nil
}

// defaultAnswer picks each question's recommended option (or the first one) and tells the agent
// the choice was automatic, so it records the decision. What only the owner may permit is not
// chosen for them (OwnerOnlyAnswer).
func defaultAnswer(r Request, mode string, waited time.Duration) Answer {
	note := " (chosen by Covey: the owner is unattended; record this decision)"
	if waited > 0 {
		note = fmt.Sprintf(" (chosen by Covey after %s without an answer; record this decision)", waited.Round(time.Second))
	}
	a := Answer{Answers: map[string][]string{}, automatic: true}
	for _, q := range r.Questions {
		if answer, needed := OwnerOnlyAnswer(q); needed {
			a.Answers[q.ID] = []string{answer + note}
			continue
		}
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

// queuedMsg is a message sent while a turn ran that the agent has not read yet.
type queuedMsg struct {
	text  string // as the owner wrote it (edits change it)
	files []Attachment
	item  string // its user item
	note  string // what Covey adds for the agent (requestNote)
}

func (q queuedMsg) prompt() string { return attachedText(q.text, q.files) + q.note }

// gatherer is implemented by drivers that read queued messages at the running turn's next tool
// result (Claude Code). Covey hands the messages over when a tool call starts, so they stay
// editable until then, and the driver reports when the agent takes each one in.
type gatherer interface {
	// gather hands messages to the agent for its next tool result; it returns how many went.
	gather(msgs []queuedMsg) (int, error)
	// progressCount changes whenever the agent reads a message or replies.
	progressCount() int
	// dropPending forgets messages the agent will not read and returns their items.
	dropPending() []string
}

// sendLive handles a message sent while a turn runs. Agents that take messages into a running
// turn at once (Codex) get it steered in. Otherwise it waits, editable, in Covey's queue: for a
// gatherer until the turn's next tool call, else until the turn ends. Slash commands always wait
// for the turn's end, because Claude Code stops a running turn to run one. now stops the turn so
// the message is read next.
func (m *Manager) sendLive(s *Session, q queuedMsg, now bool) {
	q.note = m.requestNote(s, q.text)
	d := s.driver()
	_, _, slash := slashCommand(q.text)
	if _, gathers := d.(gatherer); !slash && !gathers {
		if st, ok := d.(steerer); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := st.steer(ctx, q.prompt()); err == nil {
				return
			}
		}
	}
	s.modify(q.item, func(it *Item) { it.Queued = true })
	s.mu.Lock()
	s.queue = append(s.queue, q)
	n := len(s.queue)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
	if now {
		_ = m.sendNow(s, q.item)
	}
}

// steerQueued flushes queued non-slash messages into a steerer driver once an open
// permission/question request has been answered and the turn is actively working again.
func (m *Manager) steerQueued(s *Session) {
	d := s.driver()
	if _, gathers := d.(gatherer); gathers {
		return
	}
	st, ok := d.(steerer)
	if !ok {
		return
	}
	s.mu.Lock()
	var take, keep []queuedMsg
	for _, q := range s.queue {
		if _, _, slash := slashCommand(q.text); slash {
			keep = append(keep, q)
		} else {
			take = append(take, q)
		}
	}
	if len(take) == 0 {
		s.mu.Unlock()
		return
	}
	s.queue = keep
	n := len(keep)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
	texts := make([]string, 0, len(take))
	for _, q := range take {
		texts = append(texts, q.prompt())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := st.steer(ctx, strings.Join(texts, "\n\n")); err != nil {
		s.mu.Lock()
		s.queue = append(take, s.queue...)
		n = len(s.queue)
		s.mu.Unlock()
		s.update(func(i *Info) { i.Queued = n })
		return
	}
	for _, q := range take {
		s.takenIn(q.item)
	}
}

// gatherQueued hands the queued messages (not slash commands) to a gatherer; its driver calls
// it when the running turn starts a tool call.
func (m *Manager) gatherQueued(s *Session) {
	g, ok := s.driver().(gatherer)
	if !ok {
		return
	}
	s.mu.Lock()
	var take, keep []queuedMsg
	for _, q := range s.queue {
		if _, _, slash := slashCommand(q.text); slash {
			keep = append(keep, q)
		} else {
			take = append(take, q)
		}
	}
	if len(take) == 0 {
		s.mu.Unlock()
		return
	}
	s.queue = keep
	n := len(keep)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
	if sent, err := g.gather(take); err != nil {
		s.mu.Lock()
		s.queue = append(take[sent:], s.queue...)
		n = len(s.queue)
		s.mu.Unlock()
		s.update(func(i *Info) { i.Queued = n })
	}
}

// takenIn marks a queued message read by the agent: it moves to where the agent read it.
func (s *Session) takenIn(item string) {
	if s.modify(item, func(it *Item) { it.Queued = false }) {
		s.moveToEnd(item, false)
	}
}

// sendQueued starts the next turn with messages that waited for the turn to end: a slash
// command on its own, or the messages before the next slash command as one prompt.
func (m *Manager) sendQueued(s *Session) bool {
	s.mu.Lock()
	if len(s.queue) == 0 {
		s.mu.Unlock()
		return false
	}
	n := 1
	if _, _, slash := slashCommand(s.queue[0].text); !slash {
		for n < len(s.queue) {
			if _, _, slash := slashCommand(s.queue[n].text); slash {
				break
			}
			n++
		}
	}
	q := append([]queuedMsg(nil), s.queue[:n]...)
	s.queue = append([]queuedMsg(nil), s.queue[n:]...)
	left := len(s.queue)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = left })
	texts := make([]string, 0, len(q))
	for _, x := range q {
		s.takenIn(x.item)
		texts = append(texts, x.prompt())
	}
	go m.deliver(s, strings.Join(texts, "\n\n"))
	return true
}

// sendNow stops the running turn so a queued message is read next.
func (m *Manager) sendNow(s *Session, item string) error {
	s.mu.Lock()
	found := false
	for i, q := range s.queue {
		if q.item == item {
			// It goes first, on its own unless it is a plain message after plain messages.
			s.queue = append(append([]queuedMsg{q}, s.queue[:i]...), s.queue[i+1:]...)
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		if it, ok := s.item(item); !ok || !it.Queued {
			return fmt.Errorf("%w: the agent already read this message", ErrBadRequest)
		}
	}
	d := s.driver()
	if d == nil || !s.Info().busy() {
		if found && d != nil {
			m.sendQueued(s)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.interrupt(ctx)
}

// EditQueued changes or withdraws (remove) a message the agent has not read yet.
func (m *Manager) EditQueued(id, item, text string, remove, now bool) (Item, error) {
	s, err := m.Get(id)
	if err != nil {
		return Item{}, err
	}
	if now {
		return Item{}, m.sendNow(s, item)
	}
	note := ""
	if !remove {
		note = m.requestNote(s, text)
	}
	s.mu.Lock()
	at := -1
	for i, q := range s.queue {
		if q.item == item {
			at = i
			break
		}
	}
	if at < 0 {
		s.mu.Unlock()
		return Item{}, fmt.Errorf("%w: the agent already read this message", ErrBadRequest)
	}
	if !remove && strings.TrimSpace(text) == "" && len(s.queue[at].files) == 0 {
		s.mu.Unlock()
		return Item{}, fmt.Errorf("%w: empty message", ErrBadRequest)
	}
	if remove {
		s.queue = append(s.queue[:at:at], s.queue[at+1:]...)
	} else {
		s.queue[at].text, s.queue[at].note = text, note
	}
	n := len(s.queue)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
	if remove {
		s.remove(item)
		return Item{}, nil
	}
	s.modify(item, func(it *Item) { it.Text = text })
	it, _ := s.item(item)
	return it, nil
}

// deliver starts a turn with text (the user item is already shown).
func (m *Manager) deliver(s *Session, text string) {
	if _, _, slash := slashCommand(text); !slash && m.planReturn(s, text) {
		return
	}
	if s.Info().QuotaWait != 0 {
		s.update(func(i *Info) { i.QuotaWait, i.QuotaWhy = 0, "" }) // a turn starts: its end decides
	}
	s.busy.Lock()
	m.restartForCompact(s)
	if err := m.ensureLiveLocked(s); err != nil {
		s.busy.Unlock()
		return
	}
	d := s.driver()
	if d != nil {
		s.setStatus(StatusWorking, "Thinking")
	}
	s.busy.Unlock()
	if d == nil {
		return
	}
	s.update(func(i *Info) { i.TurnRetries, i.RetryNote = 0, "" })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := m.applyProjectMode(ctx, s, d); err != nil {
		s.fail(err)
		return
	}
	if name, args, ok := slashCommand(text); ok {
		if name == "compact" || name == "compress" {
			s.forgetRequestsTold()
		}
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
	// Work lost with the previous process: the agent hears first, so it can resume it.
	if note := s.takeLostWork(); note != "" {
		text = note + "\n\n" + text
	}
	// A note before a slash command would make it ordinary text; it goes with the message after.
	if _, _, slash := slashCommand(text); !slash {
		if note := s.takeMoved(); note != "" {
			text = note + "\n\n" + text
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

// limitRest is how long an agent without readable limits is skipped after a limit error.
var limitRest = 30 * time.Minute

var limitRE = regexp.MustCompile(`(?i)(usage limit|rate[ _-]?limit|quota|limit (reached|exceeded|hit)|hit your limit|exhausted|too many requests|\b429\b|out of credits|weekly limit|5-hour limit|resets? (at|in) )`)

// isLimitError reports whether an error says the account ran out of usage.
func isLimitError(text string) bool { return text != "" && limitRE.MatchString(text) }

var doneRE = regexp.MustCompile(`(?i)(nothing (left|more|else|further) to (do|continue|work on)|no (remaining|further|more|pending) (work|tasks?|steps?)|all (tasks|work|items) (are )?(done|complete|completed|finished)|there is nothing to continue|task is (fully )?complete)`)

// limitFull reports a 5-hour or weekly window at its limit. A window whose reset time has
// passed is not full any more, even when a failed re-read left the old figures in place.
func limitFull(limits []Limit) (Limit, bool) {
	now := time.Now().Unix()
	for _, l := range limits {
		if l.ResetsAt > 0 && l.ResetsAt <= now {
			continue
		}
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

// hasAutoSwitch reports whether a chat should automatically switch sign-ins and wait for
// quota refresh on usage limits (controlled by Switch or manage sign-ins / Failover,
// independent of Loop mode).
func hasAutoSwitch(info Info) bool {
	if info.Failover {
		return true
	}
	return info.Plan != nil && (len(info.Plan.Targets) > 1 || info.Plan.Fallback != nil)
}

// afterTurn runs loop mode and failover once a turn ends. It returns true when it started
// something (a queued message, a continue or a failover).
func (m *Manager) afterTurn(s *Session, errText string) {
	s.mu.Lock()
	cancelled := s.cancelled
	s.cancelled = false
	compacted := s.compacting
	s.compacting = false
	s.mu.Unlock()
	// A full context compacts before anything else goes out (not right after a compaction).
	if !compacted && !cancelled && errText == "" {
		if why := m.compactDue(s); why != "" {
			m.startCompact(s, why)
			return
		}
	}
	if m.sendQueued(s) {
		return
	}
	info := s.Info()
	if errText == "" {
		s.retriesDone()
	}
	_, limFull := limitFull(info.Limits)
	if isLimitError(errText) || (errText != "" && !cancelled && limFull) {
		m.limitReached(s, errText)
		return
	}
	if hasAutoSwitch(info) && !cancelled && signInError(errText) {
		m.signInFailed(s, errText)
		return
	}
	if isTransientError(errText) && !cancelled {
		if m.retryTurn(s, errText) {
			return
		}
		m.serviceFailed(s, errText)
		return
	}
	if !info.Loop {
		return
	}
	switch {
	case cancelled:
		m.pauseLoop(s, "You stopped the turn.", "")
		return
	case errText != "":
		m.pauseLoop(s, "The turn failed: "+clipN(errText, 200), retryAlert(info))
		return
	}
	if reason, ok := m.loopDone(s); ok {
		m.pauseLoop(s, reason, loopAlert(info))
		return
	}
	// A chat on its plan's fallback moves back when its next message (this "continue" or
	// the owner's) is delivered; see deliver.
	go m.loopContinue(s)
}

// loopDone checks whether the agent said there is nothing left: the marker file, a "nothing
// left to do" reply, or several turns in a row without a tool call.
func (m *Manager) loopDone(s *Session) (string, bool) {
	info := s.Info()
	s.mu.Lock()
	signal := s.loopSignal
	s.loopSignal = ""
	s.mu.Unlock()
	if signal != "" {
		return "Nothing left to continue: " + clipN(signal, 300), true
	}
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
	if mm := loopWordRE.FindStringSubmatch(last); mm != nil {
		why := strings.TrimSpace(strings.Trim(mm[1], "*_`"))
		if why == "" {
			why = "The agent reported nothing left to do."
		}
		return "Nothing left to continue: " + clipN(why, 300), true
	}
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
	delay := loopDelay
	if m.loopQuietDelay > 0 {
		delay = m.loopQuietDelay
	}
	for {
		time.Sleep(time.Second)
		info := s.Info()
		// A stopping Covey sends nothing: the turn would die with it (resumeLoops goes on).
		if !info.Loop || info.busy() || info.Status == StatusError || m.stopping.Load() {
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
		if time.Since(idleSince) >= delay {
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
		m.pauseLoop(s, fmt.Sprintf("Loop paused: %d continues in %s.", burst-1, loopBurstSpan), loopAlert(s.Info()))
		return
	}
	if m.stopping.Load() {
		return
	}
	text := firstNonEmpty(info.LoopPrompt, "continue")
	if first {
		text += "\n\n(Covey loop mode: you get this message after each turn once background work ends. When nothing is left to do " +
			"or you cannot go on without the owner, say so in a line starting with " + LoopDoneWord + ": and the reason " +
			"(or create the file " + LoopDoneFile + " in the working folder with the reason, or run `covey chat loop-done \"reason\"`), and stop. " +
			"Covey then stops the loop and calls the owner instead of sending this again.)"
	}
	_ = m.Prompt(info.ID, text)
}

// loopResumeDelay is how long a starting agent waits before it resumes looping chats, so
// quotas and sign-ins are read first (Manager.loopResumeDelay overrides it in tests).
const loopResumeDelay = 15 * time.Second

// resumeLoops goes on with chats whose loop was on when the previous Covey agent stopped
// (an update, a restart or a reboot): nothing else would send their next "continue". A chat
// waiting for quota or a move resumes through its own watcher; a failed one waits for the owner.
func (m *Manager) resumeLoops(ctx context.Context, ids []string) {
	if len(ids) == 0 {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(cmp.Or(m.loopResumeDelay, loopResumeDelay)):
	}
	m.mu.Lock()
	list := make([]*Session, 0, len(ids))
	for _, id := range ids {
		if s := m.sessions[id]; s != nil {
			list = append(list, s)
		}
	}
	m.mu.Unlock()
	for _, s := range list {
		info := s.Info()
		if !info.Loop || info.Next != "" || info.QuotaWait != 0 || info.Status == StatusError || info.busy() ||
			info.Status == StatusStarting || info.Live {
			continue
		}
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Loop resumed after Covey's agent restarted."})
		go m.loopContinue(s)
	}
}

// pauseLoop turns loop mode off and tells the owner why. A loop that stopped by itself calls
// the owner the way alert says (empty: no alert, the owner stopped it): "ring" repeats the
// alert tone until the notification is seen, instead of the loop sending its message again.
func (m *Manager) pauseLoop(s *Session, reason, alert string) {
	s.update(func(i *Info) { i.Loop, i.LoopNote, i.QuotaWait, i.QuotaWhy = false, reason, 0, "" })
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Loop stopped. " + reason})
	if alert != "" {
		info := s.Info()
		m.notify(Notice{Kind: NoticeLoop, Title: "Loop stopped · " + info.ProviderName + ": " + info.Title, Body: reason, Chat: &info,
			Urgent: alert == LoopAlertRing})
	}
}

// loopAlert is how a chat calls the owner when its loop has nothing left to do (default: ring).
func loopAlert(i Info) string { return firstNonEmpty(i.LoopAlert, LoopAlertRing) }

// retryAlert is how a chat calls the owner when errors outlast its retries. By default a
// looping chat rings (nobody is watching it) and any other chat notifies once.
func retryAlert(i Info) string {
	if i.RetryAlert != "" {
		return i.RetryAlert
	}
	if i.Loop {
		return LoopAlertRing
	}
	return LoopAlertNotify
}

// LoopDone records that the chat's agent has nothing left to do (it ran `covey chat loop-done`):
// the loop stops at the end of the running turn, or now when no turn runs.
func (m *Manager) LoopDone(id, reason string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	reason = clipN(strings.TrimSpace(reason), 300)
	if reason == "" {
		reason = "The agent reported nothing left to do."
	}
	info := s.Info()
	if !info.Loop {
		return info, nil
	}
	if info.busy() {
		s.mu.Lock()
		s.loopSignal = reason
		s.mu.Unlock()
		return info, nil
	}
	m.pauseLoop(s, "Nothing left to continue: "+reason, loopAlert(info))
	return s.Info(), nil
}

// limitReached handles a usage limit: automatic sign-in switching and quota-refresh waiting
// belong to Switch or manage sign-ins / Failover and run even when Loop mode is off.
func (m *Manager) limitReached(s *Session, why string) {
	info := s.Info()
	m.quotaMu.Lock()
	if m.limitHits == nil {
		m.limitHits = map[string]int64{}
	}
	m.limitHits[accountKey(info.Provider, info.Account)] = time.Now().Unix()
	m.quotaMu.Unlock()
	autoSwitch := hasAutoSwitch(info)
	if !autoSwitch {
		if waitsForQuota(info) {
			m.waitForQuota(s, why)
		} else {
			m.notify(Notice{Kind: NoticeLoop, Title: info.ProviderName + ": usage limit reached", Body: clipN(why, 200), Chat: &info})
		}
		return
	}
	next, err := m.failover(s, why, failLimit)
	if err != nil {
		// All enrolled sign-ins are at their limit: wait and re-check quota automatically even
		// when Loop mode is off, since quota auto-refresh belongs to sign-in management.
		m.waitForQuota(s, why+"; no other account or agent is free: "+err.Error())
		return
	}
	m.notify(Notice{Kind: NoticeFailover, Title: info.ProviderName + " hit its limit",
		Body: "Continuing with " + next.ProviderName + accountSuffix(next.Account) + ": " + info.Title, Chat: &next})
}

// signInFailed moves a failover chat whose account cannot sign in (signed out, not eligible)
// to the next account or agent; the account rests like one at its limit.
func (m *Manager) signInFailed(s *Session, why string) {
	info := s.Info()
	m.quotaMu.Lock()
	if m.limitHits == nil {
		m.limitHits = map[string]int64{}
	}
	m.limitHits[accountKey(info.Provider, info.Account)] = time.Now().Unix()
	m.quotaMu.Unlock()
	next, err := m.failover(s, why, failSignIn)
	if err != nil {
		msg := "This account cannot sign in and no other account or agent is free: " + err.Error()
		if info.Loop {
			m.pauseLoop(s, msg, retryAlert(info))
		} else {
			s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: msg})
			m.notify(Notice{Kind: NoticeFailover, Title: info.ProviderName + accountSuffix(info.Account) + " cannot sign in", Body: clipN(msg, 200), Chat: &info})
		}
		return
	}
	m.notify(Notice{Kind: NoticeFailover, Title: info.ProviderName + accountSuffix(info.Account) + " cannot sign in",
		Body: "Continuing with " + next.ProviderName + accountSuffix(next.Account) + ": " + info.Title, Chat: &next})
}

func accountSuffix(a string) string {
	if a == "" {
		return ""
	}
	return " (" + a + ")"
}

// failoverOrder is where work goes after the current account: the chat's plan (its metered
// agents, then the fallback), else the settings' order, else the same agent's other accounts
// and then the other agents.
func (m *Manager) failoverOrder(cur Info) []Target {
	if cur.Plan != nil {
		out := append([]Target(nil), cur.Plan.Targets...)
		if cur.Plan.Fallback != nil {
			out = append(out, *cur.Plan.Fallback)
		}
		return out
	}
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

func sameTarget(a, b Target) bool { return a.Provider == b.Provider && a.Account == b.Account }

func isFallback(plan *Plan, t Target) bool {
	return plan != nil && plan.Fallback != nil && sameTarget(*plan.Fallback, t)
}

// targetFree reports whether a target can take work now: installed, and (unless it is the
// plan's unmetered fallback) no 5-hour or weekly window full in the last limits read (callers
// refresh them first with refreshQuotas).
func (m *Manager) targetFree(plan *Plan, t Target) (Provider, string) {
	p, err := m.provider(t.Provider)
	if err != nil || len(p.Command) == 0 || m.Launcher.lookPath(p.Command[0]) == "" {
		return p, t.Provider + " is not installed"
	}
	if !isFallback(plan, t) {
		m.quotaMu.Lock()
		q, ok := m.quotas[accountKey(t.Provider, t.Account)]
		if !ok && t.Account == "" {
			q, ok = m.quotas[t.Provider]
		}
		m.quotaMu.Unlock()
		if ok {
			if l, full := limitFull(q.Limits); full {
				return p, p.Name + accountSuffix(t.Account) + " " + l.Window + " full"
			}
		}
		m.quotaMu.Lock()
		hit := m.limitHits[accountKey(t.Provider, t.Account)]
		m.quotaMu.Unlock()
		// An agent that stopped at its limit and reports no readable limits is given a rest,
		// so work does not bounce back to it at once.
		if hit > 0 && (!ok || len(q.Limits) == 0 || q.Updated < hit) && time.Since(time.Unix(hit, 0)) < limitRest {
			return p, p.Name + accountSuffix(t.Account) + " stopped at its limit " + time.Since(time.Unix(hit, 0)).Round(time.Minute).String() + " ago"
		}
	}
	if t.Account != "" {
		if to := m.lentTo(p.ID, t.Account); to != "" {
			return p, p.Name + accountSuffix(t.Account) + " is lent to " + to
		}
	}
	return p, ""
}

// failover stops this chat and continues its work in a new chat on the next free target. limit
// tells a usage limit from a service that kept failing.
// Why a failover moves a chat.
const (
	failLimit   = "limit"
	failService = "service"
	failSignIn  = "signin"
)

func (m *Manager) failover(s *Session, why string, kind string) (Info, error) {
	cur := s.Info()
	here := Target{Provider: cur.Provider, Account: cur.Account}
	var reasons []string
	order := m.failoverOrder(cur)
	if cur.Plan != nil {
		m.refreshQuotas(cur.Plan.Targets)
	}
	for _, t := range order {
		if sameTarget(t, here) {
			continue
		}
		p, busy := m.targetFree(cur.Plan, t)
		if busy != "" {
			reasons = append(reasons, busy)
			continue
		}
		cause, stopped := "Usage limit reached", "stopped at its usage limit"
		switch kind {
		case failService:
			cause, stopped = "The agent's service kept failing", "stopped after repeated service errors"
		case failSignIn:
			cause, stopped = "This account cannot sign in", "could not sign in"
		}
		note := cause + ". The work continues with " + p.Name + accountSuffix(t.Account) + " in a new chat."
		if isFallback(cur.Plan, t) {
			note = cause + " and no other agent in the plan is free. The work continues on the unmetered fallback, " +
				p.Name + accountSuffix(t.Account) + ", until one of them has quota again."
		}
		prompt := m.handoffPrompt("continue", "Covey failover", cur,
			"the previous agent, "+cur.ProviderName+handoffAccount(cur.Account)+", "+stopped+" ("+clipN(why, 160)+")")
		next, err := m.moveTo(s, p, t, prompt, note)
		if err != nil {
			reasons = append(reasons, p.Name+": "+err.Error())
			continue
		}
		return next, nil
	}
	if len(reasons) == 0 {
		return Info{}, fmt.Errorf("no other agent is installed")
	}
	return Info{}, fmt.Errorf("%s", strings.Join(reasons, "; "))
}

// moveTo stops this chat and continues its work in a new chat on target t.
func (m *Manager) moveTo(s *Session, p Provider, t Target, prompt, note string) (Info, error) {
	cur := s.Info()
	mode := ""
	if cur.Mode == CoveyYOLO || (cur.Mode != "" && cur.Mode == providerYOLO(cur.Provider, m)) {
		mode = firstNonEmpty(p.YOLO, CoveyYOLO)
	}
	// The old agent must be gone before the new one takes over its lock.
	s.stopDriver()
	group := firstNonEmpty(cur.Group, cur.ID)
	next, err := m.Create(CreateRequest{Provider: t.Provider, Account: t.Account, Cwd: cur.Cwd, Model: t.Model, Effort: t.Effort,
		Mode: mode, Title: cur.Title, Prompt: prompt, Loop: cur.Loop, Interaction: cur.Interaction, Failover: true, WaitQuota: cur.WaitQuota,
		LoopPrompt: cur.LoopPrompt, LoopAlert: firstNonEmpty(cur.LoopAlert, LoopAlertRing), RetryLimit: cur.RetryLimit, RetryAlert: cur.RetryAlert,
		Plan: cur.Plan, Group: group, Workspace: cur.Workspace, cpu: cur.CPU, from: cur.ID, parent: cur.Parent, origin: cur.Origin, alertsTo: cur.AlertsTo, alertsSet: cur.AlertsSet})
	if err != nil {
		return Info{}, err
	}
	if cur.HubUnlocked || m.Secrets().Granted("chat:"+cur.ID) {
		if m.Secrets().CopyGrant("chat:"+cur.ID, "chat:"+next.ID) {
			m.setChatUnlocked(next.ID, true)
			next.HubUnlocked = true
		}
	}
	s.update(func(i *Info) { i.Group, i.Next, i.Loop = group, next.ID, false })
	m.adoptChildren(cur.ID, next.ID)
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: note})
	return next, nil
}

// planReturn moves a chat that runs on its plan's fallback back to the first metered agent
// with quota again, carrying text (the message about to be sent: the owner's or loop mode's
// "continue") to the new chat. It runs as a message is delivered, between turns, and reports
// whether it moved the work.
func (m *Manager) planReturn(s *Session, text string) bool {
	cur := s.Info()
	if cur.Plan == nil || cur.Next != "" || !isFallback(cur.Plan, Target{Provider: cur.Provider, Account: cur.Account}) {
		return false
	}
	if !s.startMove() {
		return false
	}
	defer s.endMove()
	return m.backToPlan(s, text, 5*time.Minute)
}

// refreshQuotas re-reads, side by side, the limits of targets last read over five minutes ago,
// so a check across a long plan takes one read's time.
func (m *Manager) refreshQuotas(targets []Target) { m.refreshQuotasWithin(targets, 5*time.Minute) }

// refreshQuotasWithin re-reads, side by side, the limits of targets last read over age ago.
func (m *Manager) refreshQuotasWithin(targets []Target, age time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, t := range targets {
		m.quotaMu.Lock()
		q, ok := m.quotas[accountKey(t.Provider, t.Account)]
		m.quotaMu.Unlock()
		if ok && age > 0 && time.Since(time.Unix(q.Updated, 0)) <= age {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.accountQuota(ctx, t.Provider, t.Account, true)
		}()
	}
	wg.Wait()
}

// yoloFor turns another agent's "approve everything" mode into p's own (or Covey's YOLO for an
// agent without one), so YOLO survives a plan or failover that starts a different agent.
func (m *Manager) yoloFor(p Provider, mode string) string {
	if mode == "" || mode == CoveyYOLO || mode == p.YOLO {
		return mode
	}
	for _, o := range m.Providers() {
		if o.YOLO == mode {
			return firstNonEmpty(p.YOLO, CoveyYOLO)
		}
	}
	return mode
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

// ChatAgent is the alert agent key of a finished chat: a reply to its notification continues it.
func ChatAgent(chat string) string { return "chat:" + chat }

// AlertAnswer answers a chat request from a notification button (option "1"–"9") or reply
// (text); a reply to a finished chat's notification (ChatAgent) is its next message.
func (m *Manager) AlertAnswer(agent, option, text string) error {
	rest, ok := strings.CutPrefix(agent, "chat:")
	if ok && rest != "" && !strings.Contains(rest, ":") {
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("%w: type the next message", ErrBadRequest)
		}
		s, err := m.Get(rest)
		if err != nil {
			return err
		}
		return m.prompt(s, strings.TrimRight(text, " \n\t"), nil, false, true)
	}
	chat, prefix, ok2 := strings.Cut(rest, ":")
	if !ok || !ok2 || chat == "" || prefix == "" {
		return fmt.Errorf("%w: not a chat request", ErrBadRequest)
	}
	s, err := m.Get(chat)
	if err != nil {
		return err
	}
	if idStr, isTracked := strings.CutPrefix(prefix, trackedAlertPrefix); isTracked {
		return m.answerTrackedAlert(s, idStr, option, text)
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

// permitNow answers a permission request by AutoPermit: allow, or deny with the reason when it
// would remove a top-level path. It reports whether a choice was sent.
func (m *Manager) permitNow(s *Session, it Item, why string) bool {
	if it.Request.requireOwner {
		return false
	}
	home := envValue(m.Launcher.environ(), "HOME")
	allow, refused := AutoPermit(it.Request.tool, it.Request.input, home)
	want := "deny"
	if allow {
		want = "allow"
	}
	for _, c := range it.Request.Choices {
		if c.Kind != want {
			continue
		}
		go func() {
			if err := m.Answer(s.Info().ID, Answer{Request: it.ID, Choice: c.ID, Text: refused, automatic: true}); err != nil {
				return
			}
			if allow {
				s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Covey approved \"" + it.Request.Title + "\" (" + why + ")"})
			} else {
				s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: refused})
			}
		}()
		return true
	}
	return false
}

// checkPlan validates a work plan and, without an agent named, starts on its first metered
// agent with quota (else the fallback).
func (m *Manager) checkPlan(req *CreateRequest) error {
	pl := req.Plan
	if err := m.validatePlan(pl); err != nil {
		return err
	}
	all := append([]Target(nil), pl.Targets...)
	if pl.Fallback != nil {
		all = append(all, *pl.Fallback)
	}
	if req.Provider != "" {
		return nil
	}
	pick := all[0]
	m.refreshQuotas(pl.Targets)
	for _, t := range all {
		if _, busy := m.targetFree(pl, t); busy == "" {
			pick = t
			break
		}
	}
	req.Provider, req.Account = pick.Provider, pick.Account
	req.Model, req.Effort = firstNonEmpty(req.Model, pick.Model), firstNonEmpty(req.Effort, pick.Effort)
	return nil
}
