// A chat's timeline and state: items, a change log that clients follow by sequence number, open requests and the journal on disk.
package agentchat

import (
	"bufio"
	"bytes"
	"context"
	"covey/internal/fileutil"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// maxOps is how many changes a client can be behind before it gets a full reset.
	maxOps = 4000
	// resetItems is how many recent items a reset sends; older ones are fetched on demand.
	resetItems = 120
	maxOutput  = 12 << 10
)

// driver speaks one agent protocol for one session.
type driver interface {
	// start launches the agent and opens a new session or resumes s.info.NativeID.
	start(ctx context.Context) error
	// prompt starts a turn; it returns once the agent accepted it.
	prompt(ctx context.Context, text string) error
	interrupt(ctx context.Context) error
	// answer replies to an open request (its item ID is a.Request).
	answer(ctx context.Context, a Answer) error
	// configure applies a model, mode or effort change.
	configure(ctx context.Context, key, value string) error
	stop()
	done() <-chan struct{}
}

type op struct {
	seq   int64
	item  string // item ID changed in full
	delta string // item ID with appended text
	text  string
	info  bool
	reset bool // items moved or went away: clients fetch the timeline again
}

// Session is one chat.
type Session struct {
	m   *Manager
	dir string

	journalMu      sync.Mutex
	journalRemoved bool

	quiet bool // Covey's own check chat (see CreateRequest.quiet)

	procRoot atomic.Pointer[procRoot] // the agent process Covey started (processes.go)
	cpuMu    sync.Mutex               // one CPU change at a time (cpu.go)
	cpuNoted atomic.Int64             // the agent process written to agentProcessFile

	mu                 sync.Mutex
	info               Info
	projectModePending bool // a live sibling chat applies the project's mode on its next turn
	// cmdSeq is the sequence number at which info.Commands last changed: event replies
	// leave the list out for a client that already has it (about 9 KB a status change).
	cmdSeq  int64
	items   []*Item
	index   map[string]*Item
	ops     []op
	changed chan struct{}
	drv     driver
	// saved is the item version last written to the journal (by ID).
	saved     map[string]string
	infoDirty bool
	rewrite   bool // the journal must be written again in full (an item moved or went away)
	lastUse   time.Time
	lastPoll  time.Time // the last Events call from a client in front, for watched
	waiters   int       // long polls from clients in front
	bgGen     int       // changes when background tasks change (lost_work.go)
	// alertedAway: the last alert about this chat went to the owner's other devices, so they
	// are told when it is answered or the chat moves on (Manager.resolved).
	alertedAway     bool
	alertedOperator string // pending-action notification recipient
	blockedAlertID  int    // tracked request ID whose blocked-question alert is active for this turn
	// busy serializes starting the agent, so a prompt waits for a start in progress.
	busy sync.Mutex
	// askMu serializes answers to Covey questions across the request list and timeline.
	askMu sync.Mutex

	// A background chat's turn for its parent (background_chats.go): a message sent but not
	// started on, a finished turn the parent has not read, and one it stopped itself.
	childPending time.Time
	childNews    bool
	childHush    bool

	// Automation (automation.go).
	queue        []queuedMsg // messages for the end of the running turn
	cancelled    bool        // the owner stopped the running turn
	resend       bool        // the running turn was stopped only to send its request again (stop_helpers.go)
	loopQuiet    int         // loop turns in a row without a tool call
	loopTimes    []time.Time
	loopPending  bool
	loopSent     int
	moving       bool   // a plan move back from the fallback is under way
	retries      int    // automatic retries since the last turn that went through (retry.go)
	promptGen    int    // counts messages sent, so a pending retry sees a newer one
	retryGen     int    // bumped to call off a pending retry (StopRetry)
	loopSignal   string // the agent said there is nothing left (LoopDone), read at the turn's end
	compacting   bool   // the running turn is a compaction Covey started (compact.go)
	requestsTold bool   // the agent knows the owner's open requests (requests.go)
	compacted    bool   // Covey compacted this chat; compactLeft is what that left (compactFloor)
	compactLeft  int64
	fails        failTrack // failures that came back (stuck.go)
}

func newSession(m *Manager, info Info) *Session {
	return &Session{
		m: m, dir: filepath.Join(m.sessionsDir(), info.ID), info: info,
		index: map[string]*Item{}, changed: make(chan struct{}), saved: map[string]string{},
		lastUse: time.Now(),
	}
}

func nowMS() int64 { return time.Now().UnixMilli() }

func openingPromptID(chatID string) string { return "u-" + chatID }

// nativeHistory reports whether a resumed agent still needs to supply its old timeline.
// A saved opening message can already be present before that timeline is loaded.
func (s *Session) nativeHistory() (load bool, opening string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) == 0 {
		return true, ""
	}
	id := openingPromptID(s.info.ID)
	if s.info.LastWorked == 0 && len(s.items) == 1 && s.items[0].ID == id {
		return true, id
	}
	return false, ""
}

// bumpLocked records a change and wakes waiting clients. s.mu must be held.
func (s *Session) bumpLocked(o op) {
	s.info.Seq++
	o.seq = s.info.Seq
	s.ops = append(s.ops, o)
	if len(s.ops) > maxOps {
		s.ops = append([]op(nil), s.ops[len(s.ops)-maxOps/2:]...)
	}
	s.info.Updated = nowMS()
	close(s.changed)
	s.changed = make(chan struct{})
}

// Info returns a copy of the chat's description.
func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

// setAccountLimits records the sign-in's latest windows when the chat runs on it. It is not
// saved: the next readout after a restart brings it back.
func (s *Session) setAccountLimits(provider, account string, limits []Limit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.info.Provider != provider || s.info.Account != account || slices.Equal(s.info.AccountLimits, limits) {
		return
	}
	s.info.AccountLimits = slices.Clone(limits)
	// A limits readout is not chat activity: the chat keeps the time it last changed.
	at := s.info.Updated
	s.bumpLocked(op{info: true})
	s.info.Updated = at
}

// update changes the chat's description.
func (s *Session) update(fn func(*Info)) { s.updateAt(fn, true) }

// updateQuiet changes the description without counting as activity, so lists keep showing
// when the chat last did something (an idle agent stopped, for example).
func (s *Session) updateQuiet(fn func(*Info)) { s.updateAt(fn, false) }

func (s *Session) updateAt(fn func(*Info), touch bool) {
	s.mu.Lock()
	at, started := s.info.Updated, s.info.TurnStarted
	cmds := s.info.Commands
	before := ChildState(s.info)
	fn(&s.info)
	if s.info.Status == StatusWorking || s.info.Status == StatusError {
		s.childPending = time.Time{}
	}
	after, parent := ChildState(s.info), s.info.Parent
	// Every way a turn ends clears TurnStarted: its time adds to the chat's running time.
	if started > 0 && s.info.TurnStarted != started {
		now := nowMS()
		dur := max(0, now-started)
		s.info.WorkedMS += dur
		if dur > 0 {
			s.info.LastTurnMS = dur
		}
		s.info.LastWorked = now
	}
	s.m.fillCompactPoint(&s.info)
	clampCompactPoint(&s.info)
	if i := &s.info; i.TurnStarted > 0 && i.Usage != nil {
		i.TurnTokens = max(i.TurnTokens, i.Usage.OutputTokens-i.turnBase)
	}
	s.infoDirty = true
	s.bumpLocked(op{info: true})
	if !slices.Equal(cmds, s.info.Commands) {
		s.cmdSeq = s.info.Seq
	}
	if !touch && at > 0 {
		s.info.Updated = at
	}
	s.mu.Unlock()
	s.m.saveSoon(s)
	if parent != "" && before != after {
		go s.m.childChanged(s, before, after)
	}
}

func (s *Session) setStatus(status, activity string) {
	s.update(func(i *Info) {
		if status == StatusWorking && i.Status != StatusWorking && i.Status != StatusWaiting {
			now := nowMS()
			i.TurnStarted, i.LastWorked, i.TurnTokens, i.turnBase = now, now, 0, 0
			if i.Usage != nil {
				i.turnBase = i.Usage.OutputTokens
			}
		}
		if status == StatusIdle || status == StatusSleeping || status == StatusError {
			i.TurnStarted = 0
			i.ActiveMode = ""
			if status == StatusIdle {
				i.Unread = true
			}
		}
		i.Status, i.Activity = status, activity
		if status != StatusError {
			i.Error = ""
		}
	})
	if s.m != nil {
		s.m.notifyActivity()
	}
}

// cloneItem deep-copies an item. Stored items are never changed in place: clients hold
// copies that share nothing with them.
func cloneItem(it Item) Item {
	if it.Tool != nil {
		t := *it.Tool
		t.Diffs = append([]Diff(nil), t.Diffs...)
		it.Tool = &t
	}
	if it.Request != nil {
		r := *it.Request
		r.Choices = append([]Choice(nil), r.Choices...)
		r.Diffs = append([]Diff(nil), r.Diffs...)
		r.Questions = make([]Question, len(it.Request.Questions))
		for i, q := range it.Request.Questions {
			q.Options = append([]QOption(nil), q.Options...)
			r.Questions[i] = q
		}
		it.Request = &r
	}
	it.Plan = append([]PlanStep(nil), it.Plan...)
	return it
}

// upsert adds an item or replaces the one with its ID.
func (s *Session) upsert(it Item) {
	it = cloneItem(it)
	if it.Time == 0 {
		it.Time = nowMS()
	}
	if it.Tool != nil && len(it.Tool.Output) > maxOutput {
		it.Tool.Output = "…" + it.Tool.Output[len(it.Tool.Output)-maxOutput:]
	}
	s.mu.Lock()
	// A restart or a second delivery channel can repeat a CLI message.
	if it.NoticeKind != "" {
		for j := len(s.items) - 1; j >= 0 && j >= len(s.items)-64; j-- {
			old := s.items[j]
			if old.NoticeKind == it.NoticeKind && old.Text == it.Text {
				s.mu.Unlock()
				return
			}
		}
	}
	was := ""
	if old := s.index[it.ID]; old != nil {
		if it.Time == 0 || old.Time < it.Time {
			it.Time = old.Time
		}
		was = toolStatus(old)
		*old = it
	} else {
		cp := it
		s.items = append(s.items, &cp)
		s.index[it.ID] = &cp
	}
	note, ended := s.noteToolLocked(was, &it)
	s.bumpLocked(op{item: it.ID})
	s.mu.Unlock()
	if ended {
		s.m.afterTool(s, note)
	}
	if !it.Streaming {
		s.m.saveSoon(s)
	}
}

// item returns a copy of an item.
func (s *Session) item(id string) (Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if it := s.index[id]; it != nil {
		return cloneItem(*it), true
	}
	return Item{}, false
}

// modify changes an existing item in place.
func (s *Session) modify(id string, fn func(*Item)) bool {
	s.mu.Lock()
	it := s.index[id]
	if it == nil {
		s.mu.Unlock()
		return false
	}
	c := cloneItem(*it)
	fn(&c)
	was := toolStatus(it)
	*it = c
	note, ended := s.noteToolLocked(was, &c)
	s.bumpLocked(op{item: id})
	streaming := it.Streaming
	s.mu.Unlock()
	if ended {
		s.m.afterTool(s, note)
	}
	if !streaming {
		s.m.saveSoon(s)
	}
	return true
}

// moveToEnd puts an item after all the others. Queued messages already tell clients to
// move them when the queue flag clears. Other moves need a timeline reset.
func (s *Session) moveToEnd(id string, reset bool) {
	s.mu.Lock()
	it := s.index[id]
	if it == nil {
		s.mu.Unlock()
		return
	}
	for i, p := range s.items {
		if p == it {
			s.items = append(append(s.items[:i:i], s.items[i+1:]...), it)
			break
		}
	}
	s.rewrite = true
	s.bumpLocked(op{item: id, reset: reset})
	s.mu.Unlock()
	s.m.saveSoon(s)
}

// remove takes an item out of the chat.
func (s *Session) remove(id string) {
	s.mu.Lock()
	it := s.index[id]
	if it == nil {
		s.mu.Unlock()
		return
	}
	for i, p := range s.items {
		if p == it {
			s.items = append(s.items[:i:i], s.items[i+1:]...)
			break
		}
	}
	delete(s.index, id)
	delete(s.saved, id)
	s.rewrite = true
	s.bumpLocked(op{reset: true})
	s.mu.Unlock()
	s.m.saveSoon(s)
}

// appendText streams text into a text or thought item, creating it when needed.
func (s *Session) appendText(id, kind, text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	if it := s.index[id]; it != nil {
		it.Text += text
		it.Streaming = true
		s.bumpLocked(op{delta: id, text: text})
		s.mu.Unlock()
		return
	}
	it := &Item{ID: id, Kind: kind, Time: nowMS(), Text: text, Streaming: true}
	s.items = append(s.items, it)
	s.index[id] = it
	s.bumpLocked(op{item: id})
	s.mu.Unlock()
}

// finishStreaming marks streamed items complete (at the end of a turn or a message).
func (s *Session) finishStreaming(ids ...string) {
	s.mu.Lock()
	changed := false
	for _, it := range s.items {
		if !it.Streaming {
			continue
		}
		if len(ids) > 0 && !contains(ids, it.ID) {
			continue
		}
		it.Streaming = false
		s.bumpLocked(op{item: it.ID})
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.m.saveSoon(s)
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// openRequests counts requests still waiting for an answer.
func (s *Session) openRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, it := range s.items {
		if it.Request != nil && it.Request.State == "open" {
			n++
		}
	}
	return n
}

// closeOpenRequests marks every open request with state (the agent stopped or errored).
func (s *Session) closeOpenRequests(state string) {
	s.closeOpenRequestsWhere(state, func(Item) bool { return true })
}

// closeOpenDriverRequests closes only driver-owned permissions/questions, preserving Covey
// ask_user items so a late owner answer can still wake an idle or sleeping chat.
func (s *Session) closeOpenDriverRequests(state string) {
	s.closeOpenRequestsWhere(state, func(it Item) bool { return !strings.HasPrefix(it.ID, askPrefix) })
}

func (s *Session) closeOpenRequestsWhere(state string, match func(Item) bool) {
	s.mu.Lock()
	var ids []string
	for _, it := range s.items {
		if it.Request != nil && it.Request.State == "open" && match(*it) {
			c := cloneItem(*it)
			c.Request.State = state
			*it = c
			ids = append(ids, it.ID)
		}
	}
	for _, id := range ids {
		s.bumpLocked(op{item: id})
	}
	s.mu.Unlock()
	if len(ids) > 0 {
		s.m.saveSoon(s)
	}
}

// hasOpenAsk reports whether an ask_user question raised through Covey is still awaiting an answer.
func (s *Session) hasOpenAsk() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items {
		if it.Request != nil && it.Request.State == "open" && strings.HasPrefix(it.ID, askPrefix) {
			return true
		}
	}
	return false
}

// endRunning marks every command, tool and helper still shown as running as failed: the
// agent process that ran them has gone, so nothing will ever report them finished (a chat
// handed over at a usage limit kept two spinning commands until Covey restarted).
func (s *Session) endRunning() {
	s.mu.Lock()
	var ids []string
	for _, it := range s.items {
		toolRunning := it.Tool != nil && it.Tool.Status == "running"
		agentRunning := it.Agent != nil && it.Agent.Status == "running"
		if !toolRunning && !agentRunning {
			continue
		}
		c := cloneItem(*it)
		if toolRunning {
			c.Tool.Status = "failed"
		}
		if agentRunning {
			a := *c.Agent
			a.Status = "failed"
			c.Agent = &a
		}
		*it = c
		ids = append(ids, it.ID)
	}
	for _, id := range ids {
		s.bumpLocked(op{item: id})
	}
	s.mu.Unlock()
	if len(ids) > 0 {
		s.m.saveSoon(s)
	}
}

// watched reports whether a client is following the chat (a long poll is open or just ended).
func (s *Session) watched() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waiters > 0 || time.Since(s.lastPoll) < 5*time.Second
}

// Events waits up to wait for changes after seq and returns them, for a client showing the chat.
func (s *Session) Events(ctx context.Context, after int64, wait time.Duration) Events {
	return s.EventsFor(ctx, after, wait, true)
}

// EventsFor is Events; watching is false for a client in the background (a desktop window out
// of focus), whose polls do not keep notifications away.
func (s *Session) EventsFor(ctx context.Context, after int64, wait time.Duration, watching bool) Events {
	return s.EventsFocus(ctx, after, wait, watching, false)
}

// EventsFocus is EventsFor; focus leaves out tool runs, commands and thoughts (focus mode), so
// a remote chat in focus mode sends only the conversation.
func (s *Session) EventsFocus(ctx context.Context, after int64, wait time.Duration, watching, focus bool) Events {
	return s.EventsPage(ctx, after, wait, watching, focus, resetItems)
}

// EventsPage is EventsFocus with a reset holding only the last keep items (1…resetItems), so a
// device reading a chat over the network loads the recent part and fetches the rest on request.
func (s *Session) EventsPage(ctx context.Context, after int64, wait time.Duration, watching, focus bool, keep int) Events {
	if keep <= 0 || keep > resetItems {
		keep = resetItems
	}
	s.mu.Lock()
	s.lastUse = time.Now()
	if watching {
		s.lastPoll = s.lastUse
	}
	if after > s.info.Seq {
		after = 0 // the agent restarted from its journal: the client starts over
	}
	if after > 0 && after >= s.info.Seq && wait > 0 {
		ch := s.changed
		if watching {
			s.waiters++
		}
		s.mu.Unlock()
		t := time.NewTimer(wait)
		select {
		case <-ch:
			// Let a burst of streamed text arrive together.
			select {
			case <-time.After(120 * time.Millisecond):
			case <-ctx.Done():
			}
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
		s.mu.Lock()
		s.lastUse = time.Now()
		if watching {
			s.waiters--
			s.lastPoll = s.lastUse
		}
	}
	defer s.mu.Unlock()
	ev := s.eventsLocked(after, keep)
	if focus {
		ev = s.focusLocked(ev, keep)
	}
	return ev
}

// FocusKind says whether focus mode shows an item of this kind: the conversation, the
// questions and permissions waiting for the owner, and notices and errors.
func FocusKind(kind string) bool {
	switch kind {
	case KindTool, KindThought, KindPlan:
		return false
	}
	return true
}

// focusItem: focus mode shows it (anything waiting for the owner always shows).
func focusItem(it *Item) bool { return it.Request != nil || FocusKind(it.Kind) }

// focusLocked keeps ev's conversation items. A reset holds the last keep of them.
func (s *Session) focusLocked(ev Events, keep int) Events {
	if ev.Reset {
		ev.Items, ev.More = nil, false
		for i := len(s.items) - 1; i >= 0; i-- {
			if !focusItem(s.items[i]) {
				continue
			}
			if len(ev.Items) == keep {
				ev.More = true
				break
			}
			ev.Items = append(ev.Items, *s.items[i])
		}
		slices.Reverse(ev.Items)
		return ev
	}
	items := ev.Items[:0]
	for _, it := range ev.Items {
		if focusItem(&it) {
			items = append(items, it)
		}
	}
	ev.Items = items
	deltas := ev.Deltas[:0]
	for _, d := range ev.Deltas {
		if it := s.index[d.ID]; it != nil && focusItem(it) {
			deltas = append(deltas, d)
		}
	}
	ev.Deltas = deltas
	return ev
}

func (s *Session) eventsLocked(after int64, keep int) Events {
	ev := Events{Seq: s.info.Seq}
	if after > 0 && after >= s.info.Seq {
		return ev
	}
	first := int64(-1)
	if len(s.ops) > 0 {
		first = s.ops[0].seq
	}
	reset := false
	for _, o := range s.ops {
		if o.seq > after && o.reset {
			reset = true
			break
		}
	}
	if reset || after <= 0 || first < 0 || after < first-1 {
		info := s.info
		ev.Reset, ev.Info = true, &info
		start := 0
		if len(s.items) > keep {
			start, ev.More = len(s.items)-keep, true
		}
		for _, it := range s.items[start:] {
			ev.Items = append(ev.Items, *it)
		}
		return ev
	}
	full := map[string]bool{}
	var order []string
	deltas := map[string]*strings.Builder{}
	var dorder []string
	infoChanged := false
	for _, o := range s.ops {
		if o.seq <= after {
			continue
		}
		switch {
		case o.info:
			infoChanged = true
		case o.item != "":
			if !full[o.item] {
				full[o.item] = true
				order = append(order, o.item)
			}
		case o.delta != "":
			if deltas[o.delta] == nil {
				deltas[o.delta] = &strings.Builder{}
				dorder = append(dorder, o.delta)
			}
			deltas[o.delta].WriteString(o.text)
		}
	}
	if infoChanged {
		info := s.info
		if s.cmdSeq <= after {
			info.Commands = nil // unchanged since the client's copy; it keeps its own
		}
		ev.Info = &info
	}
	// Keep the timeline's order for new items.
	pos := map[string]int{}
	for i, it := range s.items {
		pos[it.ID] = i
	}
	sortByPos(order, pos)
	for _, id := range order {
		if it := s.index[id]; it != nil {
			ev.Items = append(ev.Items, *it)
		}
	}
	for _, id := range dorder {
		if !full[id] {
			ev.Deltas = append(ev.Deltas, Delta{ID: id, Text: deltas[id].String()})
		}
	}
	return ev
}

func sortByPos(ids []string, pos map[string]int) {
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && pos[ids[j]] < pos[ids[j-1]]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
}

// Before returns up to limit items older than the item with ID before.
func (s *Session) Before(before string, limit int) ([]Item, bool) {
	return s.BeforeFocus(before, limit, false)
}

// BeforeFocus is Before; focus counts and returns only the items focus mode shows.
func (s *Session) BeforeFocus(before string, limit int, focus bool) ([]Item, bool) {
	return s.BeforePage(before, limit, focus, 0)
}

// BeforePage can count conversation messages instead of raw events. Mobile
// scrolls get useful context even when each message has many tool events.
func (s *Session) BeforePage(before string, limit int, focus bool, messages int) ([]Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	end := len(s.items)
	if before != "" {
		for i, it := range s.items {
			if it.ID == before {
				end = i
				break
			}
		}
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if messages > 0 {
		return s.historyPageLocked(end, focus, min(messages, 24))
	}
	if focus {
		var out []Item
		i := end - 1
		for ; i >= 0 && len(out) < limit; i-- {
			if focusItem(s.items[i]) {
				out = append(out, *s.items[i])
			}
		}
		slices.Reverse(out)
		more := false
		for ; i >= 0; i-- {
			if focusItem(s.items[i]) {
				more = true
				break
			}
		}
		return out, more
	}
	start := max(0, end-limit)
	out := make([]Item, 0, end-start)
	for _, it := range s.items[start:end] {
		out = append(out, *it)
	}
	return out, start > 0
}

func (s *Session) historyPageLocked(end int, focus bool, target int) ([]Item, bool) {
	const maxItems = 240
	const byteBudget = 160 << 10
	i, messages, size := end-1, 0, 0
	var page []Item
	for i >= 0 && len(page) < maxItems && messages < target {
		it := s.items[i]
		if focus && !focusItem(it) {
			i--
			continue
		}
		raw, _ := json.Marshal(it)
		if len(page) > 0 && size+len(raw)+1 > byteBudget {
			break
		}
		page = append(page, *it)
		size += len(raw) + 1
		if it.Parent == "" && (it.Kind == KindUser || it.Kind == KindText) {
			messages++
		}
		i--
	}
	if focus {
		for i >= 0 && !focusItem(s.items[i]) {
			i--
		}
	}
	slices.Reverse(page)
	return page, i >= 0
}

// --- journal ---

// save writes the description and appends items that changed since the last save.
func (s *Session) save() error {
	s.journalMu.Lock()
	defer s.journalMu.Unlock()
	if s.journalRemoved {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	s.mu.Lock()
	info := s.info
	firstSave := len(s.saved) == 0
	var lines [][]byte
	for _, it := range s.items {
		if it.Streaming {
			continue
		}
		b, err := json.Marshal(it)
		if err != nil {
			continue
		}
		if s.saved[it.ID] == string(b) {
			continue
		}
		s.saved[it.ID] = string(b)
		lines = append(lines, b)
	}
	s.infoDirty = false
	total := len(s.saved)
	rewrite := s.rewrite
	s.rewrite = false
	s.mu.Unlock()
	// A failed write leaves the items marked saved: the next save rewrites the whole journal
	// from memory instead, so nothing that was shown is lost on disk.
	retry := func(err error) error {
		s.mu.Lock()
		s.rewrite = true
		s.mu.Unlock()
		return err
	}
	if rewrite {
		if err := s.compact(); err != nil {
			return retry(err)
		}
	} else if firstSave && len(lines) > 0 {
		// The first accepted message must be written successfully before Create returns.
		journal := append(bytes.Join(lines, []byte{'\n'}), '\n')
		if err := writeAtomic(filepath.Join(s.dir, "items.jsonl"), journal); err != nil {
			return retry(err)
		}
	} else if len(lines) > 0 {
		f, err := os.OpenFile(filepath.Join(s.dir, "items.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return retry(err)
		}
		var werr error
		for _, l := range lines {
			if _, err := f.Write(append(l, '\n')); err != nil && werr == nil {
				werr = err
			}
		}
		if err := f.Close(); err != nil && werr == nil {
			werr = err
		}
		if werr != nil {
			return retry(werr)
		}
		if st, err := os.Stat(filepath.Join(s.dir, "items.jsonl")); err == nil && st.Size() > 2<<20 && st.Size() > int64(total)*4096 {
			_ = s.compact() // the append is on disk; a failed compaction only leaves it longer
		}
	}
	info.Live = false
	s.m.rememberModels(info)
	b, _ := json.MarshalIndent(info, "", " ")
	return writeAtomic(filepath.Join(s.dir, "info.json"), b)
}

// removeJournal serializes deletion with a save already picked up by the flusher.
func (s *Session) removeJournal() error {
	s.journalMu.Lock()
	defer s.journalMu.Unlock()
	if err := os.RemoveAll(s.dir); err != nil {
		return err
	}
	s.journalRemoved = true
	return nil
}

// compact rewrites the journal with only the latest version of each item.
func (s *Session) compact() error {
	s.mu.Lock()
	var buf []byte
	for _, it := range s.items {
		if it.Streaming {
			continue
		}
		b, _ := json.Marshal(it)
		buf = append(append(buf, b...), '\n')
	}
	s.mu.Unlock()
	return writeAtomic(filepath.Join(s.dir, "items.jsonl"), buf)
}

func writeAtomic(path string, b []byte) error {
	return fileutil.WriteAtomic(path, b, 0o600)
}

// loadSession reads a chat from its journal.
func loadSession(m *Manager, dir string) (*Session, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "info.json"))
	if err != nil {
		return nil, err
	}
	var info Info
	if err := json.Unmarshal(raw, &info); err != nil || info.ID == "" {
		return nil, errors.New("bad chat description")
	}
	info.Requests = nil      // registerChat reads the list
	info.AccountLimits = nil // a later readout brings the current ones
	info.SecretWait, info.HubUnlocked = nil, false
	m.fillCompactPoint(&info)
	s := newSession(m, info)
	s.dir = dir
	if f, err := os.Open(filepath.Join(dir, "items.jsonl")); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			var it Item
			if json.Unmarshal(sc.Bytes(), &it) != nil || it.ID == "" {
				continue
			}
			s.saved[it.ID] = sc.Text()
			if old := s.index[it.ID]; old != nil {
				*old = it
			} else {
				cp := it
				s.items = append(s.items, &cp)
				s.index[it.ID] = &cp
			}
		}
		_ = f.Close()
	}
	for _, it := range s.items {
		if it.Request != nil && it.Request.State == "open" {
			it.Request.State = "cancelled"
		}
		if it.Tool != nil && it.Tool.Status == "running" {
			it.Tool.Status = "failed"
		}
		it.Queued = false // the agent that held it has gone
	}
	s.info.Live, s.info.ActiveMode = false, ""
	if s.info.Status != StatusError {
		s.info.Status = StatusSleeping
	}
	s.info.Activity, s.info.TurnStarted = "", 0
	if s.info.Background > 0 && s.info.LostWork == nil {
		// Saved by a Covey that ended without recording it: that work is gone.
		names := make([]string, 0, len(s.info.BackgroundTasks))
		for _, t := range s.info.BackgroundTasks {
			names = append(names, t.Name)
		}
		s.info.LostWork = &LostWork{At: s.info.Updated, Reason: "Covey's agent stopped", Count: s.info.Background, Tasks: names}
	}
	s.info.Background, s.info.BackgroundTasks = 0, nil
	return s, nil
}
