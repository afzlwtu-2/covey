// ACP driver: speaks the Agent Client Protocol to agents that implement it natively (agy acp, qwen --acp, gemini --acp, opencode acp and owner-added agents).
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// defaultACPSteerAckWait is how long steer() waits to confirm a concurrent session/prompt was
	// not immediately rejected (e.g. -32603 while waiting for permission or older agy < 1.5.0).
	defaultACPSteerAckWait = 250 * time.Millisecond
	// defaultACPSteerIdleTimeout finishes a steered turn when agy's second session/prompt RPC stays
	// open after the final assistant message finished streaming with no tools or requests open.
	defaultACPSteerIdleTimeout = 45 * time.Second
)

var (
	errSteerUnsupported       = errors.New("agent does not support concurrent ACP steering")
	errSteerWaitingPermission = errors.New("waiting for a permission or question answer")
	errSteerNoActiveTurn      = errors.New("no active turn to steer")
)

type acpDriver struct {
	m *Manager
	s *Session
	p Provider

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	rpc    *rpcConn
	closed chan struct{}
	stderr *tailBuffer

	canSteer         bool // override for tests; production enables for agy
	steerAckWait     time.Duration
	steerIdleTimeout time.Duration

	mu               sync.Mutex
	sessionID        string
	caps             acpCaps
	config           []acpConfigOption
	askedModel       string                // the model Covey last asked for (model_switch.go)
	pending          map[string]acpPending // item ID → permission request
	curText          string                // item ID of the text or thought being streamed
	curKind          string
	replaying        bool // drop history the agent replays on session/load
	importing        bool // keep it: the chat has no items yet
	inFlight         int
	turnGen          uint64
	steered          bool
	idleEnded        bool
	sawPostSteerText bool
	runningTools     map[string]bool
	lastNotify       time.Time
	p1Ended          chan struct{}
	p1EndedClosed    bool
}

type acpPending struct {
	id      json.RawMessage
	options []acpPermOption
}

type acpCaps struct {
	LoadSession bool `json:"loadSession"`
	Prompt      struct {
		Image bool `json:"image"`
	} `json:"promptCapabilities"`
	Session struct {
		Resume *struct{} `json:"resume"`
		List   *struct{} `json:"list"`
	} `json:"sessionCapabilities"`
}

type acpConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category"`
	Type         string `json:"type"`
	CurrentValue string `json:"currentValue"`
	Options      []struct {
		Value       string `json:"value"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"options"`
}

type acpPermOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type acpSessionResult struct {
	SessionID string `json:"sessionId"`
	Models    *struct {
		Current   string `json:"currentModelId"`
		Available []struct {
			ID          string `json:"modelId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModels"`
	} `json:"models"`
	Modes *struct {
		Current   string   `json:"currentModeId"`
		Available []Option `json:"availableModes"`
	} `json:"modes"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
}

func newACPDriver(m *Manager, s *Session, p Provider) *acpDriver {
	return &acpDriver{m: m, s: s, p: p, closed: make(chan struct{}), stderr: &tailBuffer{max: 4096},
		pending: map[string]acpPending{}, runningTools: map[string]bool{},
		steerAckWait: defaultACPSteerAckWait, steerIdleTimeout: defaultACPSteerIdleTimeout}
}

func (d *acpDriver) supportsConcurrentSteer() bool {
	return d.canSteer || loginFamily(d.p.ID) == "agy" || strings.HasPrefix(d.p.ID, "agy")
}

// launchRPC starts an agent process that speaks JSON-RPC on stdio.
func launchRPC(m *Manager, p Provider, dir string, stderr io.Writer, onRequest func(json.RawMessage, string, json.RawMessage),
	onNotify func(string, json.RawMessage), args ...string) (*exec.Cmd, io.WriteCloser, *rpcConn, chan struct{}, error) {
	cmd, err := m.Launcher.command(context.Background(), p, dir, args...)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, nil, err
	}
	closed := make(chan struct{})
	conn := newRPCConn(stdout, stdin, onRequest, onNotify)
	go func() {
		_ = cmd.Wait()
		<-conn.Done()
		close(closed)
	}()
	return cmd, stdin, conn, closed, nil
}

func acpInitParams() map[string]any {
	return map[string]any{"protocolVersion": 1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "covey", "title": "Covey", "version": "1"}}
}

func (d *acpDriver) start(ctx context.Context) error {
	info := d.s.Info()
	cmd, stdin, conn, closed, err := launchRPC(d.m, d.p, info.Cwd, d.s.cliStderr(d.stderr), d.onRequest, d.onNotify)
	if err != nil {
		return err
	}
	d.cmd, d.stdin, d.rpc = cmd, stdin, conn
	d.s.setProcRoot(cmd)
	go func() { <-closed; close(d.closed) }()
	var init struct {
		Caps acpCaps `json:"agentCapabilities"`
	}
	if err := d.rpc.Call(ctx, "initialize", acpInitParams(), &init); err != nil {
		return d.exitError(err)
	}
	d.caps = init.Caps
	var res acpSessionResult
	base := map[string]any{"cwd": info.Cwd, "mcpServers": []any{}}
	if info.NativeID != "" {
		base["sessionId"] = info.NativeID
		load, opening := d.s.nativeHistory()
		switch {
		case !load && init.Caps.Session.Resume != nil:
			err = d.rpc.Call(ctx, "session/resume", base, &res)
		case init.Caps.LoadSession:
			d.mu.Lock()
			d.replaying, d.importing = true, load
			d.mu.Unlock()
			err = d.rpc.Call(ctx, "session/load", base, &res)
			d.mu.Lock()
			d.replaying, d.importing = false, false
			d.curText = ""
			d.mu.Unlock()
			d.s.finishStreaming()
			if opening != "" {
				d.s.moveToEnd(opening, true)
			}
		case init.Caps.Session.Resume != nil:
			err = d.rpc.Call(ctx, "session/resume", base, &res)
		default:
			err = errors.New(d.p.Name + " cannot reopen saved sessions")
		}
		res.SessionID = info.NativeID
		if re := (*rpcError)(nil); err != nil && info.Moved != nil && !(errors.As(err, &re) && re.Code == rpcAuthRequired) {
			// Some agents keep sessions by folder and cannot open one in another.
			delete(base, "sessionId")
			res = acpSessionResult{}
			if err = d.rpc.Call(ctx, "session/new", base, &res); err == nil {
				d.s.updateQuiet(func(i *Info) {
					if i.Moved != nil {
						i.Moved = &MovedChat{At: i.Moved.At, From: i.Moved.From, Fresh: true}
					}
				})
			}
		}
	} else {
		err = d.rpc.Call(ctx, "session/new", base, &res)
	}
	if err != nil {
		if re, ok := err.(*rpcError); ok && re.Code == rpcAuthRequired {
			return fmt.Errorf("%s needs you to sign in: run %s once in a terminal", d.p.Name, d.p.Command[0])
		}
		return d.exitError(err)
	}
	d.mu.Lock()
	d.sessionID = res.SessionID
	d.config = res.ConfigOptions
	d.mu.Unlock()
	d.s.update(func(i *Info) {
		i.NativeID = res.SessionID
		i.Images = init.Caps.Prompt.Image
		d.applyOptions(i, res)
	})
	// Bring the agent to the settings chosen in Covey.
	if info.Model != "" && info.Model != d.s.Info().Model {
		_ = d.configure(ctx, "model", info.Model)
	}
	mode := info.Mode
	reported := d.s.Info()
	if mode == CoveyYOLO && d.p.YOLO != "" &&
		slices.ContainsFunc(reported.Modes, func(option Option) bool { return option.ID == d.p.YOLO }) {
		mode = d.p.YOLO
	}
	if mode != "" && mode != CoveyYOLO && mode != reported.Mode {
		if err := d.configure(ctx, "mode", mode); err != nil {
			return fmt.Errorf("%s could not apply permissions mode %q: %w", d.p.Name, mode, err)
		}
	}
	if info.Effort != "" {
		_ = d.configure(ctx, "effort", info.Effort)
	}
	d.s.update(func(i *Info) {
		if mode != "" {
			i.Mode = mode
		}
		if info.Model != "" {
			i.Model = info.Model
		}
		if info.Effort != "" {
			i.Effort = info.Effort
		}
	})
	return nil
}

// applyOptions fills models, modes and effort from a session result or config update.
func (d *acpDriver) applyOptions(i *Info, res acpSessionResult) {
	var efforts []string
	sawEffort := false
	// ACP lists the efforts of the current model only; the others keep what they offered
	// when they were current.
	known := map[string][]string{}
	if d.m != nil {
		for _, m := range d.m.Known()[knownKey(i.Provider, i.Account)].Models {
			if len(m.Efforts) > 0 {
				known[m.ID] = m.Efforts
			}
		}
	}
	for _, m := range i.Models {
		if len(m.Efforts) > 0 {
			known[m.ID] = m.Efforts
		}
	}
	for _, c := range res.ConfigOptions {
		switch c.Category {
		case "model":
			i.Models = i.Models[:0:0]
			for _, o := range c.Options {
				i.Models = append(i.Models, Option{ID: o.Value, Name: o.Name, Description: o.Description})
			}
			i.Model = c.CurrentValue
		case "mode":
			i.Modes = i.Modes[:0:0]
			for _, o := range c.Options {
				i.Modes = append(i.Modes, Option{ID: o.Value, Name: o.Name, Description: o.Description})
			}
			if i.Mode != CoveyYOLO {
				i.Mode = c.CurrentValue
			}
		case "thought_level":
			sawEffort = true
			for _, o := range c.Options {
				efforts = append(efforts, o.Value)
			}
			i.Effort = c.CurrentValue
		}
	}
	if len(i.Models) == 0 && res.Models != nil {
		for _, m := range res.Models.Available {
			i.Models = append(i.Models, Option{ID: m.ID, Name: m.Name, Description: m.Description})
		}
		i.Model = res.Models.Current
	}
	if len(i.Modes) == 0 && res.Modes != nil {
		i.Modes = res.Modes.Available
		if i.Mode != CoveyYOLO {
			i.Mode = res.Modes.Current
		}
	}
	for k := range i.Models {
		m := &i.Models[k]
		switch {
		case m.ID == i.Model && sawEffort:
			m.Efforts = efforts
		case m.ID == i.Model && len(res.ConfigOptions) > 0:
			m.Efforts = nil // the current model offers no effort
		default:
			m.Efforts = known[m.ID]
		}
	}
	addCoveyYOLO(i, d.p)
}

var coveyYOLOOption = Option{ID: CoveyYOLO, Name: "YOLO", Description: "Approve routine permission requests through Covey"}

// addCoveyYOLO offers Covey's approve-everything mode when the agent has none of its own.
func addCoveyYOLO(i *Info, p Provider) {
	for _, m := range i.Modes {
		if m.ID == CoveyYOLO || (p.YOLO != "" && m.ID == p.YOLO) {
			return
		}
	}
	i.Modes = append(i.Modes, coveyYOLOOption)
}

func (d *acpDriver) exitError(err error) error {
	select {
	case <-d.closed:
	case <-time.After(300 * time.Millisecond):
		return err
	}
	if tail := strings.TrimSpace(d.stderr.String()); tail != "" {
		return fmt.Errorf("%s stopped: %s", d.p.Name, lastLines(tail, 6))
	}
	return fmt.Errorf("%s stopped before it was ready", d.p.Name)
}

func (d *acpDriver) sid() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessionID
}

// content is a prompt: the text, then attached images when the agent takes them.
func (d *acpDriver) content(text string) []map[string]any {
	blocks := []map[string]any{{"type": "text", "text": text}}
	if modelTakesImages(d.s.Info()) {
		for _, a := range d.s.attachedImages(text) {
			if data, ok := imageData(a); ok {
				blocks = append(blocks, map[string]any{"type": "image", "mimeType": a.Mime, "data": data})
			}
		}
	}
	return blocks
}

func (d *acpDriver) prompt(ctx context.Context, text string) error {
	d.mu.Lock()
	d.turnGen++
	gen := d.turnGen
	d.inFlight = 1
	d.steered = false
	d.idleEnded = false
	d.sawPostSteerText = false
	d.curText = ""
	d.curKind = ""
	d.runningTools = map[string]bool{}
	d.lastNotify = time.Now()
	d.p1Ended = make(chan struct{})
	d.p1EndedClosed = false
	d.mu.Unlock()
	go d.runPromptRPC(gen, text, false, nil)
	return nil
}

// steer dispatches a concurrent session/prompt on the same ACP sessionId (agy v1.5.0+),
// respecting the three wire quirks:
//  1. Early P1 resolution: keeps streaming/turn alive while P2 is still in flight.
//  2. Pending permission/question guard: refuses to steer while a request is open so Covey
//     keeps the message queued until the owner answers (and handles -32603 races).
//  3. Turn completion tracking: finishes the turn if a steered P2 RPC stays open after
//     streaming ends with no running tools or pending requests.
func (d *acpDriver) steer(ctx context.Context, text string) error {
	if !d.supportsConcurrentSteer() {
		return errSteerUnsupported
	}
	d.mu.Lock()
	if len(d.pending) > 0 || d.s.openRequests() > 0 || d.s.Info().Status == StatusWaiting {
		d.mu.Unlock()
		return errSteerWaitingPermission
	}
	if d.inFlight == 0 || d.idleEnded {
		d.mu.Unlock()
		return errSteerNoActiveTurn
	}
	gen := d.turnGen
	d.inFlight++
	wasSteered := d.steered
	d.steered = true
	d.sawPostSteerText = false
	d.lastNotify = time.Now()
	early := d.p1Ended
	d.mu.Unlock()

	immediate := make(chan error, 1)
	go d.runPromptRPC(gen, text, true, immediate)

	timer := time.NewTimer(d.steerAckWait)
	defer timer.Stop()
	select {
	case err := <-immediate:
		if err != nil {
			return err
		}
	case <-early:
		// P1 resolved early right after agy absorbed P2: definitely accepted.
	case <-timer.C:
		// Still in flight without immediate -32603 rejection: accepted.
	case <-ctx.Done():
	}
	if !wasSteered {
		go d.watchSteerIdle(gen)
	}
	return nil
}

func (d *acpDriver) runPromptRPC(gen uint64, text string, isSteer bool, immediate chan<- error) {
	var res struct {
		StopReason string `json:"stopReason"`
		// The turn's tokens, from agents that report them (ACP's unstable usage).
		Usage *struct {
			In         int64 `json:"inputTokens"`
			Out        int64 `json:"outputTokens"`
			CacheRead  int64 `json:"cachedReadTokens"`
			CacheWrite int64 `json:"cachedWriteTokens"`
		} `json:"usage"`
	}
	err := d.rpc.Call(context.Background(), "session/prompt", map[string]any{"sessionId": d.sid(),
		"prompt": d.content(text)}, &res)
	if u := res.Usage; err == nil && u != nil {
		d.s.update(func(i *Info) {
			if i.Usage == nil {
				i.Usage = &Usage{}
			}
			i.Usage.InputTokens += u.In
			i.Usage.OutputTokens += u.Out
			i.Usage.CacheReadTokens += u.CacheRead
			i.Usage.CacheWriteTokens += u.CacheWrite
		})
	}
	d.mu.Lock()
	if d.turnGen != gen {
		d.mu.Unlock()
		if immediate != nil {
			select {
			case immediate <- nil:
			default:
			}
		}
		return
	}
	if d.inFlight > 0 {
		d.inFlight--
	}
	// If a concurrent steer prompt was rejected while P1 is still running (e.g. -32603
	// permission race or an older agy < 1.5.0), hand the error back to steer() so Covey
	// keeps the message queued and never tears down P1.
	if isSteer && err != nil && d.inFlight > 0 {
		d.mu.Unlock()
		if immediate != nil {
			select {
			case immediate <- err:
			default:
			}
		}
		return
	}
	if immediate != nil {
		var immErr error
		if isSteer && err != nil && !errors.Is(err, errConnClosed) {
			immErr = err
		}
		select {
		case immediate <- immErr:
		default:
		}
	}
	// Early P1 resolution: another prompt (P2) is still open, so keep streaming alive and
	// do not end the turn yet.
	if d.inFlight > 0 {
		if d.p1Ended != nil && !d.p1EndedClosed {
			d.p1EndedClosed = true
			close(d.p1Ended)
		}
		d.mu.Unlock()
		return
	}
	alreadyEnded := d.idleEnded
	d.turnGen++
	d.steered = false
	d.idleEnded = false
	d.sawPostSteerText = false
	d.runningTools = map[string]bool{}
	last, lastKind := d.curText, d.curKind
	d.curText, d.curKind = "", ""
	d.mu.Unlock()
	if alreadyEnded && err == nil {
		return
	}
	msg := ""
	switch {
	case errors.Is(err, errConnClosed):
		return // the exit is reported by the manager
	case err != nil:
		msg = err.Error()
	case lastKind == KindText && acpSignInReply(d.s, last):
		// Antigravity answers an account it cannot run with this reply instead of an error.
		msg = "This account is not eligible to run " + d.p.Name + ` (it replied "Verification Required"). ` +
			"Verify the Google account in a browser, or sign in with another account."
	case res.StopReason == "refusal":
		msg = "The agent refused to continue."
	case res.StopReason == "max_tokens" || res.StopReason == "max_turn_requests":
		msg = "The agent stopped: " + strings.ReplaceAll(res.StopReason, "_", " ") + "."
	}
	d.m.turnDone(d.s, msg)
}

// watchSteerIdle tracks stream completion for steered agy turns where P2's session/prompt RPC
// can stay open after the final assistant message finished streaming.
func (d *acpDriver) watchSteerIdle(gen uint64) {
	idleTimeout := d.steerIdleTimeout
	poll := idleTimeout / 4
	if poll > 2*time.Second {
		poll = 2 * time.Second
	}
	if poll < 10*time.Millisecond {
		poll = 10 * time.Millisecond
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-d.closed:
			return
		case <-t.C:
		}
		d.mu.Lock()
		if d.turnGen != gen || d.inFlight == 0 || !d.steered || d.idleEnded {
			d.mu.Unlock()
			return
		}
		idle := d.sawPostSteerText &&
			d.curKind == KindText &&
			len(d.runningTools) == 0 &&
			len(d.pending) == 0 &&
			time.Since(d.lastNotify) >= idleTimeout
		if !idle {
			d.mu.Unlock()
			continue
		}
		if d.s.openRequests() > 0 {
			d.mu.Unlock()
			continue
		}
		// Keep turnGen, inFlight and steered intact so continued streaming on the still-open
		// steered RPC revives StatusWorking instead of leaving the chat stuck idle.
		d.idleEnded = true
		d.sawPostSteerText = false
		last, lastKind := d.curText, d.curKind
		d.curText, d.curKind = "", ""
		d.mu.Unlock()
		msg := ""
		if lastKind == KindText && acpSignInReply(d.s, last) {
			msg = "This account is not eligible to run " + d.p.Name + ` (it replied "Verification Required"). ` +
				"Verify the Google account in a browser, or sign in with another account."
		}
		d.m.turnDone(d.s, msg)
		return
	}
}

// acpSignInReply reports whether the agent's last message is only a sign-in notice.
func acpSignInReply(s *Session, id string) bool {
	it, ok := s.item(id)
	if !ok {
		return false
	}
	t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(it.Text), "⚠️ "))
	return strings.EqualFold(t, "Verification Required")
}

func (d *acpDriver) interrupt(ctx context.Context) error {
	// Open permission requests are cancelled first, as ACP requires.
	d.mu.Lock()
	pend := d.pending
	d.pending = map[string]acpPending{}
	d.mu.Unlock()
	for _, p := range pend {
		d.rpc.reply(p.id, map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil)
	}
	return d.rpc.Notify("session/cancel", map[string]string{"sessionId": d.sid()})
}

func (d *acpDriver) configOption(category string) *acpConfigOption {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.config {
		if d.config[i].Category == category {
			c := d.config[i]
			return &c
		}
	}
	return nil
}

func (d *acpDriver) configure(ctx context.Context, key, value string) error {
	category := map[string]string{"model": "model", "mode": "mode", "effort": "thought_level"}[key]
	if category == "" {
		return fmt.Errorf("%w: %s", ErrBadRequest, key)
	}
	if key == "model" {
		d.mu.Lock()
		d.askedModel = value // its config update may arrive before the reply
		d.mu.Unlock()
	}
	if c := d.configOption(category); c != nil {
		var res struct {
			ConfigOptions []acpConfigOption `json:"configOptions"`
		}
		if err := d.rpc.Call(ctx, "session/set_config_option", map[string]any{"sessionId": d.sid(), "configId": c.ID, "value": value}, &res); err != nil {
			return err
		}
		if len(res.ConfigOptions) > 0 {
			d.mu.Lock()
			d.config = res.ConfigOptions
			d.mu.Unlock()
		}
		return nil
	}
	switch key {
	case "mode":
		return d.rpc.Call(ctx, "session/set_mode", map[string]any{"sessionId": d.sid(), "modeId": value}, nil)
	case "model":
		return d.rpc.Call(ctx, "session/set_model", map[string]any{"sessionId": d.sid(), "modelId": value}, nil)
	}
	return fmt.Errorf("%s has no %s setting", d.p.Name, key)
}

func (d *acpDriver) answer(ctx context.Context, a Answer) error {
	d.mu.Lock()
	p, ok := d.pending[a.Request]
	delete(d.pending, a.Request)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: request is gone", ErrBadRequest)
	}
	if a.Choice == "" {
		d.rpc.reply(p.id, map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil)
		return nil
	}
	d.rpc.reply(p.id, map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": a.Choice}}, nil)
	return nil
}

func (d *acpDriver) stop() {
	if d.stdin != nil {
		_ = d.stdin.Close()
	}
	if d.cmd == nil || d.cmd.Process == nil {
		return
	}
	stopProcess(d.cmd, d.closed)
}

func (d *acpDriver) done() <-chan struct{} { return d.closed }

func (d *acpDriver) onRequest(id json.RawMessage, method string, params json.RawMessage) {
	if method != "session/request_permission" {
		d.rpc.reply(id, nil, &rpcError{Code: rpcMethodNotFound, Message: "Covey does not provide " + method})
		return
	}
	var req struct {
		ToolCall acpToolCall     `json:"toolCall"`
		Options  []acpPermOption `json:"options"`
	}
	if json.Unmarshal(params, &req) != nil {
		d.rpc.reply(id, nil, &rpcError{Code: rpcInvalidParams, Message: "bad permission request"})
		return
	}
	itemID := "r-" + newID()
	d.mu.Lock()
	d.pending[itemID] = acpPending{id: id, options: req.Options}
	d.mu.Unlock()
	tool, _ := d.s.item("t-" + req.ToolCall.ID)
	t := Tool{}
	if tool.Tool != nil {
		t = *tool.Tool
	}
	req.ToolCall.apply(&t)
	r := &Request{Kind: "permission", Title: firstNonEmpty(t.Title, "Allow this action?"), Detail: t.Input, Diffs: t.Diffs}
	for _, o := range req.Options {
		kind := "deny"
		switch o.Kind {
		case "allow_once":
			kind = "allow"
		case "allow_always":
			kind = "allow_always"
		}
		r.Choices = append(r.Choices, Choice{ID: o.OptionID, Label: o.Name, Kind: kind})
	}
	d.m.openRequest(d.s, Item{ID: itemID, Request: r})
}

type acpToolCall struct {
	ID        string                  `json:"toolCallId"`
	Title     *string                 `json:"title"`
	Kind      *string                 `json:"kind"`
	Status    *string                 `json:"status"`
	Content   []acpContent            `json:"content"`
	Locations []struct{ Path string } `json:"locations"`
	RawInput  json.RawMessage         `json:"rawInput"`
	RawOutput json.RawMessage         `json:"rawOutput"`
}

type acpContent struct {
	Type    string `json:"type"`
	Content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

// apply copies a tool call (or an update to it) onto t.
func (c acpToolCall) apply(t *Tool) {
	if c.Title != nil {
		t.Title = *c.Title
		if t.Name == "" {
			t.Name = *c.Title
		}
	}
	if c.Kind != nil {
		t.Kind = map[string]string{"read": "read", "edit": "edit", "delete": "edit", "move": "edit", "search": "search",
			"execute": "exec", "think": "agent", "fetch": "fetch"}[*c.Kind]
		if t.Kind == "" {
			t.Kind = "other"
		}
	}
	if c.Status != nil {
		t.Status = map[string]string{"pending": "running", "in_progress": "running", "completed": "done", "failed": "failed"}[*c.Status]
	}
	if len(c.RawInput) > 0 && t.Input == "" {
		var in map[string]any
		if json.Unmarshal(c.RawInput, &in) == nil {
			for _, k := range []string{"command", "cmd", "file_path", "path", "absolute_path", "pattern", "query", "url"} {
				if v, ok := in[k].(string); ok && v != "" {
					t.Input = v
					break
				}
				if v, ok := in[k].([]any); ok && len(v) > 0 {
					parts := make([]string, 0, len(v))
					for _, x := range v {
						parts = append(parts, fmt.Sprint(x))
					}
					t.Input = strings.Join(parts, " ")
					break
				}
			}
		}
	}
	if t.Input == "" && len(c.Locations) > 0 {
		t.Input = c.Locations[0].Path
	}
	var out strings.Builder
	var diffs []Diff
	for _, ct := range c.Content {
		switch ct.Type {
		case "content":
			if ct.Content.Type == "text" {
				out.WriteString(ct.Content.Text)
			}
		case "diff":
			diffs = append(diffs, diffOf(ct.Path, ct.OldText, ct.NewText))
		}
	}
	if out.Len() > 0 {
		t.Output = clip(out.String())
	} else if len(c.RawOutput) > 0 && t.Output == "" {
		var s string
		if json.Unmarshal(c.RawOutput, &s) == nil {
			t.Output = clip(s)
		} else if m := map[string]any{}; json.Unmarshal(c.RawOutput, &m) == nil {
			for _, k := range []string{"output", "stdout", "content", "result"} {
				if v, ok := m[k].(string); ok {
					t.Output = clip(v)
					break
				}
			}
		}
	}
	if len(diffs) > 0 {
		t.Diffs = diffs
	}
}

func (d *acpDriver) onNotify(method string, params json.RawMessage) {
	var n struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &n) != nil {
		return
	}
	d.mu.Lock()
	foreign := n.SessionID != "" && d.sessionID != "" && n.SessionID != d.sessionID
	replay := d.replaying
	d.mu.Unlock()
	if method != "session/update" {
		if !foreign && !replay {
			d.s.cliEvent(method, params)
		}
		return
	}
	var u struct {
		Kind    string          `json:"sessionUpdate"`
		Content json.RawMessage `json:"content"`
		Entries []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"entries"`
		ModeID        string            `json:"currentModeId"`
		ConfigOptions []acpConfigOption `json:"configOptions"`
		Title         *string           `json:"title"`
		Used          int64             `json:"used"`
		Size          int64             `json:"size"`
		Cost          *struct {
			Amount float64 `json:"amount"`
		} `json:"cost"`
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Input       *struct {
				Hint string `json:"hint"`
			} `json:"input"`
		} `json:"availableCommands"`
	}
	if json.Unmarshal(n.Update, &u) != nil {
		return
	}
	if !foreign && !replay && d.s.cliEvent(u.Kind, n.Update) {
		return
	}
	d.m.noteType(d.p.ID, "acp", u.Kind)
	if u.Kind == "available_commands_update" {
		cmds := make([]Command, 0, len(u.Commands))
		for _, c := range u.Commands {
			cmd := Command{Name: strings.TrimPrefix(c.Name, "/"), Description: c.Description}
			if c.Input != nil {
				cmd.Hint = c.Input.Hint
			}
			cmds = append(cmds, cmd)
		}
		d.s.update(func(i *Info) { i.Commands = cmds })
		return
	}
	d.mu.Lock()
	d.lastNotify = time.Now()
	replaying, importing := d.replaying, d.importing
	d.mu.Unlock()
	if replaying && !importing {
		return
	}
	switch u.Kind {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
		var chunk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &chunk) != nil || chunk.Type != "text" {
			return
		}
		kind := map[string]string{"agent_message_chunk": KindText, "agent_thought_chunk": KindThought, "user_message_chunk": KindUser}[u.Kind]
		d.mu.Lock()
		if d.curKind != kind || d.curText == "" {
			if d.curText != "" {
				prev := d.curText
				d.mu.Unlock()
				d.s.finishStreaming(prev)
				d.mu.Lock()
			}
			d.curText, d.curKind = kind+"-"+newID(), kind
		}
		if kind == KindText && d.steered && !replaying {
			d.sawPostSteerText = true
		} else if kind == KindThought && !replaying {
			d.sawPostSteerText = false
		}
		id := d.curText
		d.mu.Unlock()
		d.s.appendText(id, kind, chunk.Text)
		if !replaying && kind == KindThought {
			if it, ok := d.s.item(id); ok {
				d.activityUpdate(thoughtHeadline(it.Text))
			} else {
				d.activityUpdate("Thinking")
			}
		} else if !replaying && kind == KindText {
			d.activityUpdate("Writing")
		}
	case "tool_call", "tool_call_update":
		d.endText()
		var c acpToolCall
		if json.Unmarshal(n.Update, &c) != nil || c.ID == "" {
			return
		}
		id := "t-" + c.ID
		it, ok := d.s.item(id)
		t := Tool{}
		if ok && it.Tool != nil {
			t = *it.Tool
		}
		c.apply(&t)
		if t.Status == "" {
			t.Status = "running"
		}
		d.mu.Lock()
		if d.runningTools == nil {
			d.runningTools = map[string]bool{}
		}
		if !replaying {
			d.sawPostSteerText = false
		}
		if t.Status == "running" {
			d.runningTools[c.ID] = true
		} else {
			delete(d.runningTools, c.ID)
		}
		d.mu.Unlock()
		d.s.upsert(Item{ID: id, Kind: KindTool, Tool: &t})
		if !replaying && t.Status == "running" {
			d.activityUpdate(firstNonEmpty(t.Title, "Working"))
		}
	case "plan":
		d.endText()
		steps := make([]PlanStep, 0, len(u.Entries))
		for _, e := range u.Entries {
			steps = append(steps, PlanStep{Text: e.Content, Status: e.Status})
		}
		d.s.upsert(Item{ID: "plan-" + d.s.info.ID, Kind: KindPlan, Plan: steps})
	case "current_mode_update":
		d.s.update(func(i *Info) {
			if i.Mode != CoveyYOLO {
				i.Mode = u.ModeID
			}
		})
	case "config_option_update":
		d.mu.Lock()
		d.config = u.ConfigOptions
		asked := d.askedModel
		d.mu.Unlock()
		var notice string
		d.s.update(func(i *Info) {
			before := i.Model
			d.applyOptions(i, acpSessionResult{ConfigOptions: u.ConfigOptions})
			notice = i.acpModel(before, asked)
		})
		d.s.cliNotice("notice", notice, "")
	case "session_info_update":
		if u.Title != nil && strings.TrimSpace(*u.Title) != "" {
			d.s.update(func(i *Info) { i.Title = *u.Title })
		}
	case "usage_update":
		d.s.update(func(i *Info) {
			if i.Usage == nil {
				i.Usage = &Usage{}
			}
			i.Usage.ContextUsed, i.Usage.ContextSize = u.Used, u.Size
			if u.Cost != nil {
				i.Usage.CostUSD = u.Cost.Amount
			}
		})
	}
}

func (d *acpDriver) endText() {
	d.mu.Lock()
	id := d.curText
	d.curText, d.curKind = "", ""
	d.mu.Unlock()
	if id != "" {
		d.s.finishStreaming(id)
	}
}

// activityUpdate records live agent work and revives StatusWorking if watchSteerIdle ended a
// steered turn early while the agent's session/prompt RPC was still actively streaming.
func (d *acpDriver) activityUpdate(activity string) {
	var rearm bool
	var gen uint64
	d.mu.Lock()
	wasIdleEnded := d.idleEnded
	hasOpenRPC := d.inFlight > 0
	if wasIdleEnded {
		d.idleEnded = false
		if d.steered && d.closed != nil && d.steerIdleTimeout > 0 {
			rearm = true
			gen = d.turnGen
		}
	}
	d.mu.Unlock()
	if wasIdleEnded || (hasOpenRPC && d.s.Info().Status == StatusIdle) {
		d.s.setStatus(StatusWorking, activity)
		if rearm {
			go d.watchSteerIdle(gen)
		}
		return
	}
	d.s.setStatusIfWorking(activity)
}

// setStatusIfWorking updates the activity line while a turn runs.
func (s *Session) setStatusIfWorking(activity string) {
	s.mu.Lock()
	working := s.info.Status == StatusWorking && s.info.Activity != activity
	s.mu.Unlock()
	if working {
		s.update(func(i *Info) { i.Activity = activity })
	}
}

// thoughtHeadline returns a concise one-line status from a streaming thought so ACP agents
// like Antigravity show live progress instead of a generic "Thinking" label.
func thoughtHeadline(text string) string {
	var line string
	for _, raw := range strings.Split(strings.TrimSpace(text), "\n") {
		s := strings.TrimSpace(strings.TrimLeft(raw, "#*-•> "))
		s = strings.ReplaceAll(s, "**", "")
		s = strings.ReplaceAll(s, "`", "")
		if s != "" {
			line = s
		}
	}
	if line == "" {
		return "Thinking"
	}
	r := []rune(line)
	if len(r) > 100 {
		return strings.TrimSpace(string(r[:99])) + "…"
	}
	return line
}
