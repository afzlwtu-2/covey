package agents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type sessionMeta struct {
	ID           string `json:"id"`
	ProviderID   string `json:"providerId"`
	Title        string `json:"title"`
	Cwd          string `json:"cwd"`
	Model        string `json:"model"`
	Effort       string `json:"effort,omitempty"`
	Mode         string `json:"mode"`
	AgentMode    string `json:"agentMode,omitempty"`
	AcpSessionID string `json:"acpSessionId,omitempty"`
	LoadSession  bool   `json:"loadSession,omitempty"`
	// Replay: the session was started outside Covey, so its first load writes the history
	// the agent replays into the journal.
	Replay    bool   `json:"replay,omitempty"`
	Status    string `json:"status"`
	Preview   string `json:"preview"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Muted     bool   `json:"muted,omitempty"`
}

// API errors carry an HTTP status and a stable code.
type apiError struct {
	status        int
	code, message string
}

func (e *apiError) Error() string { return e.message }

func errf(status int, code, format string, a ...any) *apiError {
	return &apiError{status: status, code: code, message: fmt.Sprintf(format, a...)}
}

var (
	errTooMany = errf(429, "too_many_sessions", "at most %d agent sessions can run at once on this device; end an idle one from its thread menu (End session)", maxLiveSessions)
)

const (
	maxLiveSessions = 8
	maxPromptBytes  = 256 << 10
	coalesceWindow  = 50 * time.Millisecond
	persistInterval = time.Second
)

type agentProc struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *os.File
	conn   *rpcConn
	stderr *tailBuffer
	done   chan struct{}
	init   acpInitializeResult
}

type pendingPerm struct {
	rpcID   json.RawMessage
	conn    *rpcConn
	itemID  string
	options []PermOption
}

type subscriber struct{ ch chan []byte }

// Session is one agent conversation; while live it owns one agent process.
type Session struct {
	m    *Manager
	dir  string
	prov Provider

	startMu     sync.Mutex // serializes session startup across a continuation and its first prompt
	mu          sync.Mutex
	meta        sessionMeta
	loaded      bool
	items       []Item
	index       map[string]int
	itemSeq     map[string]int64
	seq         int64
	jr          *journal
	lastPersist map[string]time.Time
	dirty       map[string]bool
	flushTimer  *time.Timer
	lastFlush   time.Time
	subs        map[*subscriber]struct{}

	proc       *agentProc
	slot       bool // holds one of the manager's live-session slots
	stopping   bool
	worker     bool
	queue      []string
	turnActive bool
	loading    bool
	perms      map[string]*pendingPerm
	curText    map[string]string // kind → item id of the text run being streamed
	curMsg     map[string]string // kind → ACP messageId of that run
	turnNo     int
	localSeq   int

	modes         []acpMode
	modesViaCfg   string // config option id when modes come only from configOptions
	models        []NamedItem
	modelCfg      string // config option id for the model selector
	modelLegacy   bool   // `models` + session/set_model
	desiredMode   string
	desiredModel  string
	desiredEffort string
	effort        acpConfigOption
	usageCommand  string
	configuring   bool
	started       bool
	opening       bool
	modesObserved bool
}

func newID() string {
	var b [9]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Session) summaryLocked() Summary {
	return Summary{ID: s.meta.ID, ProviderID: s.meta.ProviderID, Title: s.meta.Title, Cwd: s.meta.Cwd,
		Status: s.meta.Status, Model: s.meta.Model, Mode: s.meta.Mode, UpdatedAt: s.meta.UpdatedAt, Preview: s.meta.Preview, Muted: s.meta.Muted}
}

// Thread-only capabilities stay out of the session list and its broadcasts.
func (s *Session) settingsLocked() map[string]any {
	var efforts []NamedItem
	for _, v := range s.effort.values() {
		efforts = append(efforts, NamedItem{ID: v.Value, Label: v.Name})
	}
	live := s.started && s.proc != nil && !s.stopping
	command := ""
	if live {
		command = s.usageCommand
	}
	return map[string]any{
		"models": s.models, "efforts": efforts, "effort": s.meta.Effort,
		"usageCommand": command, "live": live,
		"canResume": !live && !s.stopping && s.meta.LoadSession && s.meta.AcpSessionID != "",
	}
}

func (s *Session) Summary() Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summaryLocked()
}

func (s *Session) persistMetaLocked() {
	_ = writeJSONAtomic(filepath.Join(s.dir, "meta.json"), s.meta)
}

// ensureLoadedLocked reads the journal on first use; streaming items and open permission
// prompts from before a restart are closed and re-stamped so reconnecting clients see them.
func (s *Session) ensureLoadedLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	items, seqs, maxSeq := loadJournal(s.dir)
	s.items, s.itemSeq, s.seq = items, seqs, maxSeq
	s.index = map[string]int{}
	for i, it := range s.items {
		s.index[it.ID] = i
	}
	s.jr, _ = openJournal(s.dir)
	for i := range s.items {
		it := s.items[i]
		changed := false
		if it.Streaming {
			it.Streaming, changed = false, true
		}
		if it.Kind == "permission" && it.Resolved == "" {
			it.Resolved, changed = "cancelled", true
		}
		if it.Kind == "tool" && it.Status == "running" && s.meta.Status != "running" && s.meta.Status != "waiting" {
			it.Status, changed = "failed", true
		}
		if changed {
			s.items[i] = it
			s.emitLocked(it.ID)
		}
	}
}

func (s *Session) nextLocalID(prefix string) string {
	s.localSeq++
	return fmt.Sprintf("%s-%d-%s", prefix, s.localSeq, newID()[:6])
}

// upsertLocked stores an item version. Streaming versions are coalesced (≥ 50 ms apart); any
// other item first flushes pending streaming text so clients see events in order.
func (s *Session) upsertLocked(it Item, streaming bool) {
	if it.At == "" {
		it.At = nowStamp()
	}
	if i, ok := s.index[it.ID]; ok {
		s.items[i] = it
	} else {
		s.index[it.ID] = len(s.items)
		s.items = append(s.items, it)
	}
	s.meta.UpdatedAt = nowStamp()
	if streaming {
		s.dirty[it.ID] = true
		if s.flushTimer != nil {
			return
		}
		if wait := coalesceWindow - time.Since(s.lastFlush); wait > 0 {
			s.flushTimer = time.AfterFunc(wait, func() {
				s.mu.Lock()
				s.flushTimer = nil
				s.flushDirtyLocked()
				s.mu.Unlock()
			})
			return
		}
		s.flushDirtyLocked()
		return
	}
	delete(s.dirty, it.ID)
	s.flushDirtyLocked()
	s.emitLocked(it.ID)
}

func (s *Session) flushDirtyLocked() {
	if len(s.dirty) == 0 {
		return
	}
	ids := make([]string, 0, len(s.dirty))
	for id := range s.dirty {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return s.index[a] - s.index[b] })
	clear(s.dirty)
	for _, id := range ids {
		s.emitLocked(id)
	}
	s.lastFlush = time.Now()
}

func (s *Session) emitLocked(id string) {
	i, ok := s.index[id]
	if !ok {
		return
	}
	it := s.items[i]
	s.seq++
	s.itemSeq[id] = s.seq
	if !it.Streaming || time.Since(s.lastPersist[id]) >= persistInterval {
		si := storedItem(it)
		s.jr.write(journalRecord{Seq: s.seq, Item: &si})
		s.lastPersist[id] = time.Now()
	} else {
		s.jr.write(journalRecord{Seq: s.seq})
	}
	if s.jr != nil && s.jr.size > maxJournalBytes {
		s.compactLocked()
	}
	b, _ := json.Marshal(map[string]any{"type": "item", "seq": s.seq, "item": it})
	s.broadcastLocked(b)
}

// compactLocked rewrites the journal with current items, trimming the oldest tool output first.
func (s *Session) compactLocked() {
	total := 0
	for _, it := range s.items {
		total += len(it.Output) + len(it.Diff) + len(it.Input) + len(it.Markdown) + len(it.Text) + 256
	}
	const keep = 2 << 10
	for i := range s.items {
		if total <= trimTargetBytes {
			break
		}
		it := &s.items[i]
		if it.Kind != "tool" {
			continue
		}
		for _, f := range []*string{&it.Output, &it.Diff, &it.Input} {
			if len(*f) > keep {
				total -= len(*f) - keep
				*f = clipText(*f, keep) + "\n[trimmed]"
			}
		}
	}
	_ = s.jr.rewrite(s.items, s.itemSeq, s.seq)
}

func (s *Session) broadcastLocked(b []byte) {
	for sub := range s.subs {
		select {
		case sub.ch <- b:
		default: // too slow: drop it; the client reconnects with since
			close(sub.ch)
			delete(s.subs, sub)
		}
	}
}

// summaryChangedLocked persists the summary and sends it. Every event takes a new sequence
// number (clients drop events with seq ≤ the last one they saw).
func (s *Session) summaryChangedLocked() {
	s.ensureLoadedLocked()
	s.meta.UpdatedAt = nowStamp()
	s.persistMetaLocked()
	s.seq++
	s.jr.write(journalRecord{Seq: s.seq})
	b, _ := json.Marshal(map[string]any{"type": "summary", "seq": s.seq, "summary": s.summaryLocked(), "settings": s.settingsLocked()})
	s.broadcastLocked(b)
	s.m.listChanged()
}

func (s *Session) setStatusLocked(st string) {
	if s.meta.Status == st {
		return
	}
	s.meta.Status = st
	s.summaryChangedLocked()
}

func (s *Session) noticeLocked(text string, isErr bool) {
	s.breakTextLocked()
	s.upsertLocked(Item{ID: s.nextLocalID("notice"), Kind: "notice", Text: clipText(text, 8<<10), Error: isErr}, false)
}

// breakTextLocked ends the current streamed text runs (a tool call or prompt came between).
func (s *Session) breakTextLocked() {
	for kind, id := range s.curText {
		if i, ok := s.index[id]; ok && s.items[i].Streaming {
			it := s.items[i]
			it.Streaming = false
			s.upsertLocked(it, false)
		}
		delete(s.curText, kind)
		delete(s.curMsg, kind)
	}
}

func flatten(s string, n int) string {
	return clipText(strings.Join(strings.Fields(s), " "), n)
}

// subscribe returns the snapshot event and a channel of later events, atomically.
// subscribe returns the first event and a feed of later ones. With tail > 0 a full snapshot
// carries only the last tail items (total and offset say how many exist and where they start);
// older ones come from page.
func (s *Session) subscribe(since int64, tail int) ([]byte, *subscriber) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	s.flushDirtyLocked()
	partial := since > 0 && since <= s.seq
	items := make([]Item, 0, len(s.items))
	offset := 0
	if !partial && tail > 0 && len(s.items) > tail {
		offset = len(s.items) - tail
	}
	for i := offset; i < len(s.items); i++ {
		it := s.items[i]
		if !partial || s.itemSeq[it.ID] > since {
			items = append(items, it)
		}
	}
	ev := map[string]any{"type": "snapshot", "seq": s.seq, "summary": s.summaryLocked(), "settings": s.settingsLocked(), "items": items,
		"total": len(s.items), "offset": offset}
	if partial {
		ev["partial"] = true
	}
	b, _ := json.Marshal(ev)
	sub := &subscriber{ch: make(chan []byte, 1024)}
	s.subs[sub] = struct{}{}
	return b, sub
}

// page returns up to limit items that come before position before (the offset of the oldest
// item the caller has), oldest first, with the position of the first one returned.
func (s *Session) page(before, limit int) (items []Item, offset, total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoadedLocked()
	total = len(s.items)
	before = max(0, min(before, total))
	limit = max(1, min(limit, 200))
	offset = max(0, before-limit)
	items = append([]Item(nil), s.items[offset:before]...)
	return items, offset, total
}

// setMuted silences (or restores) this session's alerts.
func (s *Session) setMuted(muted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta.Muted == muted {
		return
	}
	s.meta.Muted = muted
	s.persistMetaLocked()
	s.summaryChangedLocked()
}

func (s *Session) unsubscribe(sub *subscriber) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[sub]; ok {
		delete(s.subs, sub)
		close(sub.ch)
	}
}

// ---- prompts and the agent process ----

// open starts or resumes the process without adding a prompt to its history.
func (s *Session) open() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return errf(409, "session_stopping", "wait for the agent process to stop")
	}
	if s.started || s.opening || s.worker {
		return nil
	}
	if s.meta.AcpSessionID != "" && !s.meta.LoadSession {
		return errf(409, "session_ended", "this agent cannot resume an ended session")
	}
	s.m.workersMu.Lock()
	defer s.m.workersMu.Unlock()
	if s.m.closing.Load() {
		return errf(503, "closing", "the agent host is shutting down")
	}
	if !s.slot {
		if !s.m.acquire() {
			return errTooMany
		}
		s.slot = true
	}
	s.opening = true
	s.setStatusLocked("running")
	s.m.workers.Add(1)
	go func() {
		defer s.m.workers.Done()
		err := s.ensureStarted()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.opening = false
		if err != nil && s.proc == nil && s.slot {
			s.slot = false
			s.m.release()
		}
		if s.meta.Status == "ended" || s.m.closing.Load() {
			return
		}
		if err != nil {
			s.noticeLocked(err.Error(), true)
			s.setStatusLocked("error")
		} else if s.meta.Status == "running" && !s.turnActive && len(s.queue) == 0 {
			s.setStatusLocked("idle")
		}
	}()
	return nil
}

// enqueue adds a user prompt and starts the worker that sends prompts one turn at a time.
func (s *Session) enqueue(text string) error {
	if len(text) > maxPromptBytes {
		return errf(413, "prompt_too_large", "prompts are limited to %d KiB", maxPromptBytes>>10)
	}
	if strings.TrimSpace(text) == "" {
		return errf(400, "empty_prompt", "the prompt is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.configuring {
		return errf(409, "session_configuring", "wait for the session settings to finish changing")
	}
	s.ensureLoadedLocked()
	if s.proc == nil && s.meta.AcpSessionID != "" && !s.meta.LoadSession {
		return errf(409, "session_ended", "this agent cannot resume an ended session; start a new one")
	}
	if !s.slot && s.proc == nil {
		if !s.m.acquire() {
			return errTooMany
		}
		s.slot = true
	}
	if s.meta.Title == "" {
		s.meta.Title = flatten(firstLine(text), 80)
	}
	s.meta.Preview = flatten(text, 160)
	s.breakTextLocked()
	s.upsertLocked(Item{ID: s.nextLocalID("user"), Kind: "user", Text: text}, false)
	s.queue = append(s.queue, text)
	if s.meta.Status != "waiting" {
		s.setStatusLocked("running")
	}
	s.summaryChangedLocked()
	if !s.worker {
		s.m.workersMu.Lock()
		if !s.m.closing.Load() {
			s.worker = true
			s.m.workers.Add(1)
			go func() { defer s.m.workers.Done(); s.work() }()
		}
		s.m.workersMu.Unlock()
	}
	return nil
}

func (s *Session) work() {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 || s.m.closing.Load() {
			s.worker = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		if err := s.ensureStarted(); err != nil {
			s.mu.Lock()
			s.queue = nil
			s.worker = false
			if s.proc == nil && s.slot {
				s.slot = false
				s.m.release()
			}
			if s.meta.Status != "ended" && !s.m.closing.Load() {
				msg := err.Error()
				var ae *apiError
				if errors.As(err, &ae) {
					msg = ae.message
				}
				s.noticeLocked(msg, true)
				s.setStatusLocked("error")
				s.alertLocked("failed", msg)
			}
			s.mu.Unlock()
			return
		}
		s.runTurn()
	}
}

func (s *Session) spawn() (*agentProc, error) {
	return s.m.startProc(s.prov, s.meta.Cwd, s.onRequest, s.onNotify, s.onExit)
}

// startProc starts a provider's ACP adapter in dir. onExit runs once the process and its
// connection are gone.
func (m *Manager) startProc(prov Provider, dir string, onRequest func(*agentProc, json.RawMessage, string, json.RawMessage),
	onNotify func(*agentProc, string, json.RawMessage), onExit func(*agentProc, error)) (*agentProc, error) {
	env := m.launchEnv()
	bin := lookPathIn(prov.Command, env)
	if bin == "" {
		return nil, errf(409, "provider_not_installed", "%s", installHint(prov))
	}
	target, argv := execTarget(bin, prov.Args, env)
	cmd := exec.Command(target, argv...)
	cmd.Env = setEnv(env, "COVEY_AGENT_HOST", "acp")
	cmd.Dir = dir
	setProcAttr(cmd)
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	p := &agentProc{cmd: cmd, stdin: inW, stdout: outR, stderr: &tailBuffer{max: 16 << 10}, done: make(chan struct{})}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, p.stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{inR, inW, outR, outW} {
			f.Close()
		}
		return nil, fmt.Errorf("start %s: %w", prov.Command, err)
	}
	inR.Close()
	outW.Close()
	p.conn = newRPCConn(outR, inW,
		func(id json.RawMessage, method string, params json.RawMessage) { onRequest(p, id, method, params) },
		func(method string, params json.RawMessage) { onNotify(p, method, params) })
	go func() {
		werr := cmd.Wait()
		select {
		case <-p.conn.Done():
		case <-time.After(2 * time.Second):
			outR.Close() // a child still holds stdout open
		}
		<-p.conn.Done()
		inW.Close()
		outR.Close()
		close(p.done)
		onExit(p, werr)
	}()
	return p, nil
}

// stopProc ends an agent: close stdin (ACP's normal shutdown), then SIGTERM, then SIGKILL.
func stopProc(p *agentProc) {
	if p == nil {
		return
	}
	p.stdin.Close()
	for _, step := range []func(){
		func() { _ = killGroup(p.cmd, false) },
		func() { _ = killGroup(p.cmd, true) },
	} {
		select {
		case <-p.done:
			return
		case <-time.After(2 * time.Second):
		}
		step()
	}
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
	}
}

func (s *Session) ensureStarted() error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	s.mu.Lock()
	if s.proc != nil {
		stopping := s.stopping
		s.mu.Unlock()
		if stopping {
			return errf(409, "session_stopping", "wait for the agent process to stop")
		}
		return nil
	}
	if !s.slot {
		if !s.m.acquire() {
			s.mu.Unlock()
			return errTooMany
		}
		s.slot = true
	}
	s.stopping = false
	s.modes, s.models = nil, nil
	s.modesViaCfg, s.modelCfg = "", ""
	s.modesObserved, s.modelLegacy, s.started = false, false, false
	s.effort, s.usageCommand = acpConfigOption{}, ""
	acpID, cwd := s.meta.AcpSessionID, s.meta.Cwd
	desiredModel, desiredEffort := s.desiredModel, s.desiredEffort
	if acpID != "" && !s.meta.Replay {
		if desiredModel == "" {
			desiredModel = s.meta.Model
		}
		if desiredEffort == "" {
			desiredEffort = s.meta.Effort
		}
	}
	s.mu.Unlock()

	p, err := s.spawn()
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.meta.Status == "ended" || s.m.closing.Load() {
		s.mu.Unlock()
		stopProc(p)
		return errors.New("session ended")
	}
	s.proc = p
	s.mu.Unlock()
	fail := func(err error) error {
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		go stopProc(p)
		return err
	}

	ctx, cancel := context.WithTimeout(s.m.ctx, 90*time.Second)
	defer cancel()
	if err := p.conn.Call(ctx, "initialize", s.m.initParams(), &p.init); err != nil {
		return fail(fmt.Errorf("the agent did not start ACP (initialize: %v)%s", err, p.stderr.hint()))
	}
	s.m.observeInit(s.prov.ID, p.init)

	canLoad := p.init.AgentCapabilities.LoadSession
	var res acpSessionResult
	var err2 error
	if acpID != "" {
		if !canLoad {
			return fail(errf(409, "session_ended", "this agent cannot resume an ended session; start a new one"))
		}
		s.mu.Lock()
		s.loading = true
		s.mu.Unlock()
		err2 = p.conn.Call(ctx, "session/load", map[string]any{"sessionId": acpID, "cwd": cwd, "mcpServers": []any{}}, &res)
		s.mu.Lock()
		s.loading = false
		s.mu.Unlock()
		res.SessionID = acpID
	} else {
		err2 = p.conn.Call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &res)
	}
	if err2 != nil {
		var re *rpcError
		if errors.As(err2, &re) && re.Code == rpcAuthRequired {
			s.m.observeAuth(s.prov.ID, true)
			return fail(errf(409, "sign_in_required", "%s", signInMessage(s.prov, p.init.AuthMethods)))
		}
		return fail(fmt.Errorf("the agent could not open a session: %v%s", err2, p.stderr.hint()))
	}
	if res.SessionID == "" {
		return fail(errors.New("the agent returned no session id"))
	}
	s.m.observeAuth(s.prov.ID, false)

	s.mu.Lock()
	if s.proc != p || s.stopping {
		s.mu.Unlock()
		return errors.New("session ended while starting")
	}
	s.meta.AcpSessionID = res.SessionID
	s.meta.LoadSession = canLoad
	desiredMode := s.desiredMode
	s.meta.Replay = false
	s.desiredModel, s.desiredEffort = "", ""
	s.applySessionStateLocked(res.Modes, res.ConfigOptions, res.Models)
	modes, models := s.modes, s.models
	s.summaryChangedLocked()
	s.mu.Unlock()
	s.m.observeSession(s.prov.ID, modes, models)

	for _, setting := range []struct{ kind, value string }{
		{"model", desiredModel}, {"effort", desiredEffort},
	} {
		if setting.value == "" {
			continue
		}
		if err := s.applySelection(ctx, setting.kind, setting.value); err != nil {
			s.mu.Lock()
			s.noticeLocked(err.Error(), true)
			s.mu.Unlock()
		}
	}
	if desiredMode != "" {
		if err := s.applyMode(ctx, desiredMode); err != nil {
			s.mu.Lock()
			s.noticeLocked(err.Error(), true)
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	if s.proc == p && !s.stopping {
		s.started = true
		s.summaryChangedLocked()
	}
	s.mu.Unlock()
	return nil
}

func signInMessage(p Provider, methods []acpAuthMethod) string {
	names := make([]string, 0, len(methods))
	for _, m := range methods {
		if m.Name != "" {
			names = append(names, m.Name)
		} else {
			names = append(names, m.ID)
		}
	}
	login := p.Command
	switch p.ID {
	case "codex":
		login = "codex login"
	case "claude":
		login = "claude (then /login)"
	case "qwen":
		login = "qwen (then /auth)"
	case "gemini":
		login = "gemini"
	case "agy":
		login = "agy"
	}
	msg := "Sign in required: run " + login + " once in a terminal on this device and sign in"
	if len(names) > 0 {
		msg += " (" + strings.Join(names, "; ") + ")"
	}
	return msg
}

// applySessionStateLocked records the agent's advertised modes and models.
func (s *Session) applySessionStateLocked(ms *acpModeState, cfg []acpConfigOption, legacy *acpModelState) {
	if ms != nil {
		s.modes = ms.AvailableModes
		s.modesViaCfg = ""
		s.meta.AgentMode = ms.CurrentModeID
		s.modesObserved = true
	}
	if cfg != nil {
		s.effort = acpConfigOption{}
		s.meta.Effort = ""
	}
	for _, o := range cfg {
		switch o.Category {
		case "mode":
			if ms == nil && s.modesViaCfg == "" || s.modesViaCfg == o.ID {
				s.modes = s.modes[:0:0]
				for _, v := range o.values() {
					s.modes = append(s.modes, acpMode{ID: v.Value, Name: v.Name})
				}
				s.modesViaCfg = o.ID
				s.meta.AgentMode = o.current()
				s.modesObserved = true
			}
		case "model":
			s.models = s.models[:0:0]
			for _, v := range o.values() {
				s.models = append(s.models, NamedItem{ID: v.Value, Label: v.Name})
			}
			s.modelCfg, s.modelLegacy = o.ID, false
			s.meta.Model = o.current()
		case "thought_level":
			if len(o.values()) != 0 {
				s.effort = o
				s.meta.Effort = o.current()
			}
		}
	}
	if s.modelCfg == "" && legacy != nil {
		s.models = s.models[:0:0]
		for _, m := range legacy.AvailableModels {
			s.models = append(s.models, NamedItem{ID: m.ModelID, Label: m.Name})
		}
		s.modelLegacy = true
		s.meta.Model = legacy.CurrentModelID
	}
	if !s.modesObserved {
		s.modesObserved = true // the agent has no session modes
	}
	if s.desiredMode == "" {
		s.meta.Mode = uiModeFor(s.meta.AgentMode, s.modes)
	}
}

// applyMode maps a UI mode onto the agent's modes and selects it.
func (s *Session) applyMode(ctx context.Context, ui string) error {
	s.mu.Lock()
	p, acpID := s.proc, s.meta.AcpSessionID
	modes, viaCfg := s.modes, s.modesViaCfg
	s.mu.Unlock()
	if len(modes) == 0 {
		s.mu.Lock()
		s.desiredMode = ""
		s.meta.Mode = ""
		s.summaryChangedLocked()
		s.mu.Unlock()
		return errf(409, "mode_unavailable", "this agent has no session modes; its own permission prompts apply")
	}
	agentMode, eff := mapMode(ui, modes)
	if agentMode == "" {
		return errf(409, "mode_unavailable", "this agent offers no mode for %q or a safer one", ui)
	}
	var err error
	if viaCfg != "" {
		err = p.conn.Call(ctx, "session/set_config_option", map[string]any{"sessionId": acpID, "configId": viaCfg, "value": agentMode}, nil)
	} else {
		err = p.conn.Call(ctx, "session/set_mode", map[string]any{"sessionId": acpID, "modeId": agentMode}, nil)
	}
	if err != nil {
		return errf(502, "agent_error", "the agent refused the mode change: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.desiredMode = ""
	s.meta.AgentMode = agentMode
	s.meta.Mode = eff
	note := fmt.Sprintf("Mode: %s → agent mode “%s”", uiModeLabels[eff], modeName(agentMode, modes))
	if eff != ui {
		note = fmt.Sprintf("Mode: %s is not offered by this agent; using the safer %s → agent mode “%s”",
			uiModeLabels[ui], uiModeLabels[eff], modeName(agentMode, modes))
	}
	s.noticeLocked(note, false)
	s.summaryChangedLocked()
	return nil
}

// setSelection changes one choice at a time. A model change can replace the
// effort selector, so use the agent’s updated choices for the next edit.
func (s *Session) setSelection(ctx context.Context, kind, value string) error {
	if (kind != "model" && kind != "effort") || value == "" || len(value) > 256 {
		return errf(400, "invalid_selection", "select an offered model or effort")
	}
	s.mu.Lock()
	if !s.started || s.proc == nil || s.stopping {
		s.mu.Unlock()
		return errf(409, "session_ended", "resume the session before changing its settings")
	}
	if s.turnActive || len(s.queue) != 0 || s.configuring || s.meta.Status == "running" || s.meta.Status == "waiting" {
		s.mu.Unlock()
		return errf(409, "session_busy", "wait for the current turn or settings change to finish")
	}
	s.configuring = true
	s.mu.Unlock()
	defer s.clearConfiguring()
	return s.applySelection(ctx, kind, value)
}

func (s *Session) clearConfiguring() {
	s.mu.Lock()
	s.configuring = false
	s.mu.Unlock()
}

func (s *Session) applySelection(ctx context.Context, kind, value string) error {
	s.mu.Lock()
	p, acpID := s.proc, s.meta.AcpSessionID
	models, cfg, legacy := s.models, s.modelCfg, s.modelLegacy
	current := s.meta.Model
	known := slices.ContainsFunc(models, func(m NamedItem) bool { return m.ID == value })
	if kind == "effort" {
		cfg, legacy = s.effort.ID, false
		current = s.meta.Effort
		known = slices.ContainsFunc(s.effort.values(), func(v acpSelectValue) bool { return v.Value == value })
	}
	s.mu.Unlock()
	if value == current {
		return nil
	}
	if p == nil {
		return errf(409, "session_ended", "the agent process ended")
	}
	if !known || (cfg == "" && !legacy) {
		return errf(409, "selection_unavailable", "the agent does not offer this %s", kind)
	}

	var res acpSessionResult
	var err error
	if legacy {
		err = p.conn.Call(ctx, "session/set_model", map[string]string{"sessionId": acpID, "modelId": value}, nil)
	} else {
		err = p.conn.Call(ctx, "session/set_config_option",
			map[string]string{"sessionId": acpID, "configId": cfg, "value": value}, &res)
	}
	if err != nil {
		return errf(502, "agent_error", "the agent refused the %s change: %v", kind, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p || s.stopping {
		return errf(409, "session_ended", "the agent process ended")
	}
	if res.ConfigOptions != nil {
		s.applySessionStateLocked(nil, res.ConfigOptions, nil)
	} else if kind == "model" {
		s.meta.Model = value
	} else {
		s.meta.Effort = value
	}
	s.summaryChangedLocked()
	return nil
}

func (s *Session) runTurn() {
	s.mu.Lock()
	p, acpID := s.proc, s.meta.AcpSessionID
	if p == nil || s.stopping || len(s.queue) == 0 {
		s.mu.Unlock()
		return
	}
	text := s.queue[0]
	s.queue = s.queue[1:]
	s.turnActive = true
	s.turnNo++
	if len(s.perms) == 0 {
		s.setStatusLocked("running")
	}
	s.mu.Unlock()

	var res struct {
		StopReason string `json:"stopReason"`
	}
	err := p.conn.Call(s.m.ctx, "session/prompt", textPrompt(acpID, text), &res)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnActive = false
	s.breakTextLocked()
	s.cancelPermsLocked()
	more := len(s.queue) > 0
	if s.meta.Status == "ended" || s.stopping || s.m.closing.Load() {
		return
	}
	label := s.prov.Label
	switch {
	case err != nil:
		msg := fmt.Sprintf("%s failed: %v%s", label, err, p.stderr.hint())
		s.noticeLocked(msg, true)
		s.setStatusLocked("error")
		s.alertLocked("failed", err.Error())
	case res.StopReason == "end_turn" || res.StopReason == "":
		s.setStatusLocked("idle")
		if !more {
			s.alertLocked("done", s.meta.Title)
		}
	case res.StopReason == "cancelled":
		s.noticeLocked("Cancelled", false)
		s.setStatusLocked("idle")
	default:
		reason := map[string]string{
			"max_tokens":        "it reached its token limit",
			"max_turn_requests": "it reached its request limit for one turn",
			"refusal":           "it refused to continue",
		}[res.StopReason]
		if reason == "" {
			reason = res.StopReason
		}
		s.noticeLocked(label+" stopped: "+reason, true)
		s.setStatusLocked("idle")
		if !more {
			s.alertLocked("failed", "Stopped: "+reason)
		}
	}
	s.summaryChangedLocked()
}

func (s *Session) alertLocked(kind, body string) {
	if s.m.opts.Alert == nil || s.meta.Muted {
		return
	}
	title := map[string]string{"approval": " needs your approval", "done": " finished", "failed": " failed"}[kind]
	a := Alert{Source: s.prov.ID, Kind: kind, Title: s.prov.Label + title, Body: flatten(body, 300), SessionID: s.meta.ID}
	go s.m.opts.Alert(a)
}

func (s *Session) onExit(p *agentProc, werr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p {
		return
	}
	s.proc = nil
	s.started = false
	s.usageCommand = ""
	if s.slot {
		s.slot = false
		s.m.release()
	}
	s.breakTextLocked()
	s.cancelPermsLocked()
	if s.stopping || s.meta.Status == "ended" || s.m.closing.Load() {
		s.stopping = false
		if !s.m.closing.Load() {
			s.summaryChangedLocked()
		}
		return
	}
	msg := "The agent exited"
	if werr != nil {
		msg += " (" + werr.Error() + ")"
	}
	s.noticeLocked(msg+p.stderr.hint(), true)
	s.setStatusLocked("error")
}

// cancelPermsLocked answers every open permission prompt with `cancelled` (ACP requires it on
// cancel) and marks the items resolved.
func (s *Session) cancelPermsLocked() {
	for rid, pp := range s.perms {
		pp.conn.reply(pp.rpcID, permissionOutcome(""), nil)
		if i, ok := s.index[pp.itemID]; ok {
			it := s.items[i]
			it.Resolved = "cancelled"
			s.upsertLocked(it, false)
		}
		delete(s.perms, rid)
	}
}

func (s *Session) onRequest(p *agentProc, id json.RawMessage, method string, params json.RawMessage) {
	if method != "session/request_permission" {
		p.conn.reply(id, nil, &rpcError{Code: rpcMethodNotFound, Message: "method not found: " + method})
		return
	}
	var req acpPermissionRequest
	if err := json.Unmarshal(params, &req); err != nil || len(req.Options) == 0 {
		p.conn.reply(id, nil, &rpcError{Code: rpcInvalidParams, Message: "invalid permission request"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p || s.loading {
		p.conn.reply(id, permissionOutcome(""), nil)
		return
	}
	s.breakTextLocked()
	summary, detail := "Permission requested", ""
	if tc, err := parseToolCall(req.ToolCall); err == nil && tc.ToolCallID != "" {
		tool := s.toolItemLocked(tc)
		s.upsertLocked(tool, false)
		summary = tool.Title
		detail = tool.Diff
		if detail == "" {
			detail = tool.Input
		}
	} else if err == nil && tc.Title != nil {
		summary = *tc.Title
	}
	rid := newID()
	opts := make([]PermOption, 0, len(req.Options))
	for _, o := range req.Options {
		label := o.Name
		if label == "" {
			label = o.OptionID
		}
		opts = append(opts, PermOption{ID: o.OptionID, Label: label, Allow: strings.HasPrefix(o.Kind, "allow")})
	}
	item := Item{ID: "permission-" + rid, Kind: "permission", RequestID: rid, Summary: clipText(summary, 512),
		Detail: clipText(detail, 16<<10), Options: opts}
	s.upsertLocked(item, false)
	s.perms[rid] = &pendingPerm{rpcID: id, conn: p.conn, itemID: item.ID, options: opts}
	s.setStatusLocked("waiting")
	s.alertLocked("approval", summary)
}

func (s *Session) toolItemLocked(tc acpToolCall) Item {
	id := "tool-" + tc.ToolCallID
	it := Item{ID: id, Kind: "tool"}
	if i, ok := s.index[id]; ok {
		it = s.items[i]
	}
	applyToolCall(&it, tc)
	return it
}

func (s *Session) respond(requestID, optionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	pp := s.perms[requestID]
	if pp == nil {
		if _, ok := s.index["permission-"+requestID]; ok {
			return errf(409, "permission_resolved", "that request was already answered or cancelled")
		}
		return errf(404, "permission_not_found", "no such permission request")
	}
	if !slices.ContainsFunc(pp.options, func(o PermOption) bool { return o.ID == optionID }) {
		return errf(400, "invalid_option", "not one of the request's options")
	}
	delete(s.perms, requestID)
	pp.conn.reply(pp.rpcID, permissionOutcome(optionID), nil)
	if i, ok := s.index[pp.itemID]; ok {
		it := s.items[i]
		it.Resolved = optionID
		s.upsertLocked(it, false)
	}
	if len(s.perms) == 0 && s.meta.Status == "waiting" {
		if s.turnActive {
			s.setStatusLocked("running")
		} else {
			s.setStatusLocked("idle")
		}
	}
	return nil
}

func (s *Session) cancel() {
	s.mu.Lock()
	s.cancelPermsLocked()
	dropped := len(s.queue)
	s.queue = nil
	p, acpID, active := s.proc, s.meta.AcpSessionID, s.turnActive
	if dropped > 0 {
		s.noticeLocked(fmt.Sprintf("%d queued prompt(s) dropped", dropped), false)
	}
	if active && s.meta.Status == "waiting" {
		s.setStatusLocked("running")
	} else if !active && dropped > 0 && s.meta.Status == "running" {
		s.setStatusLocked("idle")
	}
	s.mu.Unlock()
	if active && p != nil {
		_ = p.conn.Notify("session/cancel", map[string]string{"sessionId": acpID})
	}
}

func (s *Session) setMode(ctx context.Context, ui string) error {
	if !validUIMode(ui) {
		return errf(400, "invalid_mode", "mode must be one of %s", strings.Join(UIModes, ", "))
	}
	s.mu.Lock()
	if s.configuring {
		s.mu.Unlock()
		return errf(409, "session_configuring", "wait for the session settings to finish changing")
	}
	if !s.started || s.proc == nil || s.stopping || !s.modesObserved {
		// Applied when the agent next starts.
		s.desiredMode = ui
		s.meta.Mode = ui
		s.summaryChangedLocked()
		s.mu.Unlock()
		return nil
	}
	s.configuring = true
	s.mu.Unlock()
	defer s.clearConfiguring()
	return s.applyMode(ctx, ui)
}

// end stops the process; history stays.
func (s *Session) end() {
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.cancelPermsLocked()
	s.queue = nil
	p := s.proc
	s.stopping = p != nil
	s.setStatusLocked("ended")
	s.mu.Unlock()
	if p != nil {
		stopProc(p)
	}
}

// onNotify applies session/update notifications in arrival order.
func (s *Session) onNotify(p *agentProc, method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var n struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &n) != nil {
		return
	}
	var u acpUpdate
	if json.Unmarshal(n.Update, &u) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p || (n.SessionID != "" && s.meta.AcpSessionID != "" && n.SessionID != s.meta.AcpSessionID) ||
		(s.loading && !s.meta.Replay &&
			u.SessionUpdate != "available_commands_update" && u.SessionUpdate != "config_option_update") {
		return // a session/load replays history the journal already has
	}
	switch u.SessionUpdate {
	case "agent_message_chunk":
		s.appendTextLocked("assistant", u)
	case "agent_thought_chunk":
		s.appendTextLocked("reasoning", u)
	case "user_message_chunk":
		if !s.turnActive {
			s.appendTextLocked("user", u)
		}
	case "tool_call", "tool_call_update":
		tc, err := parseToolCall(n.Update)
		if err != nil || tc.ToolCallID == "" {
			return
		}
		s.breakTextLocked()
		s.upsertLocked(s.toolItemLocked(tc), false)
	case "plan":
		s.breakTextLocked()
		steps := make([]PlanStep, 0, len(u.Entries))
		for _, e := range u.Entries {
			steps = append(steps, PlanStep{Text: clipText(e.Content, 1024), Done: e.Status == "completed"})
		}
		id := fmt.Sprintf("plan-%d", s.turnNo)
		it := Item{ID: id, Kind: "plan", Steps: steps}
		if i, ok := s.index[id]; ok {
			it.At = s.items[i].At
		}
		s.upsertLocked(it, false)
	case "current_mode_update":
		s.meta.AgentMode = u.CurrentModeID
		s.meta.Mode = uiModeFor(u.CurrentModeID, s.modes)
		s.summaryChangedLocked()
	case "config_option_update":
		s.applySessionStateLocked(nil, u.ConfigOptions, nil)
		s.meta.Mode = uiModeFor(s.meta.AgentMode, s.modes)
		s.summaryChangedLocked()
	case "available_commands_update":
		// These provider-native readouts include the 5-hour and weekly windows
		// when the account exposes them. Other slash commands stay in the composer.
		want := map[string]string{"claude": "usage", "codex": "status"}[s.prov.ID]
		command := ""
		for _, c := range u.AvailableCommands {
			if want != "" && c.Name == want {
				command = "/" + want
				break
			}
		}
		if s.usageCommand != command {
			s.usageCommand = command
			s.summaryChangedLocked()
		}
	case "session_info_update":
		if u.Title != nil && strings.TrimSpace(*u.Title) != "" {
			s.meta.Title = flatten(*u.Title, 80)
			s.summaryChangedLocked()
		}
	}
}

func (s *Session) appendTextLocked(kind string, u acpUpdate) {
	block := u.chunk()
	if block == nil {
		return
	}
	text := block.plain()
	if text == "" {
		return
	}
	for k := range s.curText {
		if k != kind { // a different stream started: close the other run
			if i, ok := s.index[s.curText[k]]; ok && s.items[i].Streaming {
				it := s.items[i]
				it.Streaming = false
				s.upsertLocked(it, false)
			}
			delete(s.curText, k)
			delete(s.curMsg, k)
		}
	}
	id := s.curText[kind]
	if u.MessageID != "" && s.curMsg[kind] != "" && u.MessageID != s.curMsg[kind] {
		if i, ok := s.index[id]; ok {
			it := s.items[i]
			it.Streaming = false
			s.upsertLocked(it, false)
		}
		id = ""
	}
	var it Item
	if i, ok := s.index[id]; ok && id != "" {
		it = s.items[i]
	} else {
		id = s.nextLocalID(kind)
		it = Item{ID: id, Kind: kind}
		s.curText[kind] = id
	}
	s.curMsg[kind] = u.MessageID
	switch kind {
	case "assistant":
		it.Markdown += text
		it.Streaming = true
		s.meta.Preview = flatten(it.Markdown, 160)
	case "reasoning":
		it.Text += text
		it.Streaming = true
	case "user":
		it.Text += text
		it.Streaming = false
	}
	s.upsertLocked(it, kind != "user")
}

// tailBuffer keeps the last bytes an agent wrote to stderr, for error notices.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

func (t *tailBuffer) hint() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.b)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	return "\n" + clipText(strings.Join(lines, "\n"), 2048)
}
