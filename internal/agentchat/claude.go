// Claude Code driver: runs `claude -p` with stream-json input and output and the Agent SDK control protocol (permissions and AskUserQuestion over stdio, model and mode changes, usage).
package agentchat

import (
	"bufio"
	"context"
	"covey/internal/fileutil"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

type claudeDriver struct {
	m *Manager
	s *Session
	p Provider

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	wmu    sync.Mutex
	closed chan struct{}
	stderr *tailBuffer

	mu       sync.Mutex
	bgTasks  map[string]BackgroundTask // background tasks by task ID, named at task_started
	next     int
	waiting  map[string]chan claudeControl // our control requests
	requests map[string]claudeRequest      // item ID → agent's can_use_tool request
	tools    map[string]string             // tool_use_id → item ID
	streamID string                        // current streamed text/thought item
	blocks   map[int]string                // content block index → item ID while streaming
	msgSeq   int
	curMsg   string
	streamed map[string]bool  // message IDs whose text arrived as partial messages
	turnOut  map[string]int64 // output tokens per message of the running turn
	// turnUse is every request's usage in the running turn, by message ID (subagents'
	// included). The result's own usage misses most cache reads of multi-request turns.
	turnUse    map[string]claudeUsage
	turnEst    map[string]int // characters streamed per message, until its usage arrives
	heard      time.Time      // when the running request started or its answer last streamed
	netFail    string         // why Covey ended the turn: Claude's API could not be reached
	shownOut   int64          // the turn's tokens last shown
	costBase   float64        // the chat's cost before this process (Claude's total starts at 0)
	model      string         // the main conversation's model, from its last reply
	compactFor string         // the model whose auto-compact point Covey last read
	// compactTried is when a mid-turn reading was last started.
	compactTried time.Time
	// Messages sent during a turn (gatherer): handed to Claude Code, not yet read.
	pend     []queuedMsg
	lateAcks int // messages Claude read since its last reply (it answers them next)
	progress int // counts replays and replies, so a wait for a follow-up turn sees one start
}

type claudeRequest struct {
	requestID string
	tool      string
	input     json.RawMessage
}

type claudeControl struct {
	Subtype  string          `json:"subtype"`
	ID       string          `json:"request_id"`
	Error    string          `json:"error"`
	Response json.RawMessage `json:"response"`
}

func newClaudeDriver(m *Manager, s *Session, p Provider) *claudeDriver {
	return &claudeDriver{m: m, s: s, p: p, closed: make(chan struct{}), stderr: &tailBuffer{max: 4096},
		waiting: map[string]chan claudeControl{}, requests: map[string]claudeRequest{},
		tools: map[string]string{}, blocks: map[int]string{}, streamed: map[string]bool{}, bgTasks: map[string]BackgroundTask{}}
}

// claudeModes are Claude Code's permission modes.
var claudeModes = []Option{
	{ID: "default", Name: "Ask", Description: "Ask before edits and commands"},
	{ID: "acceptEdits", Name: "Accept edits", Description: "Edit files without asking; ask before commands"},
	{ID: "plan", Name: "Plan", Description: "Read and plan only"},
	{ID: "auto", Name: "Auto", Description: "A classifier approves safe actions"},
	{ID: "bypassPermissions", Name: "YOLO", Description: "Approve everything"},
}

type claudeModel struct {
	Value        string   `json:"value"`
	DisplayName  string   `json:"displayName"`
	Description  string   `json:"description"`
	EffortLevels []string `json:"supportedEffortLevels"`
	// SupportsEffort false: the model takes no effort, whatever the levels say.
	SupportsEffort *bool `json:"supportsEffort"`
}

func claudeOptions(list []claudeModel) []Option {
	out := make([]Option, 0, len(list))
	for _, m := range list {
		efforts := m.EffortLevels
		if m.SupportsEffort != nil && !*m.SupportsEffort {
			efforts = nil
		}
		out = append(out, Option{ID: m.Value, Name: m.DisplayName, Description: m.Description, Efforts: efforts})
	}
	return out
}

func (d *claudeDriver) start(ctx context.Context) error {
	info := d.s.Info()
	if info.Usage != nil {
		d.costBase = info.Usage.CostUSD
	}
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--replay-user-messages", "--permission-prompt-tool", "stdio", "--allow-dangerously-skip-permissions"}
	if model := info.startModel(); model != "" {
		args = append(args, "--model", model)
	}
	if info.Mode != "" && info.Mode != CoveyYOLO {
		args = append(args, "--permission-mode", info.Mode)
	}
	if info.Effort != "" {
		args = append(args, "--effort", info.Effort)
	}
	if info.NativeID != "" {
		args = append(args, "--resume", info.NativeID)
	}
	// Files attached to the chat open without a permission prompt.
	if dir := d.s.attachDir(); os.MkdirAll(dir, 0o700) == nil {
		args = append(args, "--add-dir", dir)
	}
	cmd, err := d.m.Launcher.command(context.Background(), d.p, info.Cwd, args...)
	if err != nil {
		return err
	}
	// Covey's own Claude Code session variables must not leak into the agent.
	cmd.Env = filterEnv(cmd.Env, "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION",
		"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_PID", "CLAUDE_CODE_SESSION_ATTENDED")
	if limit := info.CompactLimit; limit > 0 {
		cmd.Env = append(filterEnv(cmd.Env, claudeCompactEnv), claudeCompactEnv+"="+claudeCompactWindow(limit))
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = d.s.cliStderr(d.stderr)
	if err := cmd.Start(); err != nil {
		return err
	}
	d.cmd, d.stdin = cmd, stdin
	d.s.setProcRoot(cmd)
	go d.read(stdout)
	go func() {
		_ = cmd.Wait()
		close(d.closed)
	}()
	var init struct {
		Models   []claudeModel `json:"models"`
		Mode     string        `json:"current_permission_mode"`
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Hint        string `json:"argumentHint"`
		} `json:"commands"`
	}
	if err := d.control(ctx, map[string]any{"subtype": "initialize",
		// Covey can stop one background task (stopTask), so an interrupt ends only the turn.
		// Without this Claude Code also kills every helper that still works.
		"perTaskStopAffordance": true}, &init); err != nil {
		return d.exitError(err)
	}
	models := claudeOptions(init.Models)
	cmds := make([]Command, 0, len(init.Commands))
	for _, c := range init.Commands {
		cmds = append(cmds, Command{Name: strings.TrimPrefix(c.Name, "/"), Description: c.Description, Hint: c.Hint})
	}
	d.s.update(func(i *Info) {
		i.Models, i.Modes, i.Images = models, claudeModes, true
		if len(cmds) > 0 {
			i.Commands = cmds
		}
		if i.Mode == "" {
			i.Mode = init.Mode
		}
		if i.Model == "" && len(models) > 0 {
			i.Model = models[0].ID
		}
	})
	return nil
}

func (d *claudeDriver) exitError(err error) error {
	select {
	case <-d.closed:
		if tail := strings.TrimSpace(d.stderr.String()); tail != "" {
			return fmt.Errorf("Claude Code stopped: %s", lastLines(tail, 6))
		}
		return errors.New("Claude Code stopped before it was ready")
	default:
		return err
	}
}

func (d *claudeDriver) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d.wmu.Lock()
	defer d.wmu.Unlock()
	select {
	case <-d.closed:
		return errConnClosed
	default:
	}
	if d.stdin == nil {
		return errConnClosed
	}
	_, err = d.stdin.Write(append(b, '\n'))
	return err
}

func (d *claudeDriver) control(ctx context.Context, req map[string]any, out any) error {
	d.mu.Lock()
	d.next++
	id := fmt.Sprintf("covey-%d", d.next)
	ch := make(chan claudeControl, 1)
	if d.waiting == nil {
		d.waiting = map[string]chan claudeControl{}
	}
	d.waiting[id] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.waiting, id)
		d.mu.Unlock()
	}()
	if err := d.write(map[string]any{"type": "control_request", "request_id": id, "request": req}); err != nil {
		return err
	}
	select {
	case r := <-ch:
		if r.Subtype == "error" {
			return errors.New(r.Error)
		}
		if out != nil && len(r.Response) > 0 {
			return json.Unmarshal(r.Response, out)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.closed:
		return errConnClosed
	}
}

func (d *claudeDriver) prompt(ctx context.Context, text string) error {
	content := []map[string]any{{"type": "text", "text": text}}
	// Attached images go inside the message, as when they are pasted into Claude Code.
	for _, a := range d.s.attachedImages(text) {
		if data, ok := imageData(a); ok {
			content = append(content, map[string]any{"type": "image",
				"source": map[string]any{"type": "base64", "media_type": a.Mime, "data": data}})
		}
	}
	d.mu.Lock()
	d.heard = time.Now()
	d.mu.Unlock()
	return d.write(map[string]any{"type": "user", "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": content}})
}

// gather hands messages sent during the turn to Claude Code, which reads them at the next tool
// result (or as its next turn) and replays each one when it does.
func (d *claudeDriver) gather(msgs []queuedMsg) (int, error) {
	for i, q := range msgs {
		d.mu.Lock()
		d.pend = append(d.pend, q)
		d.mu.Unlock()
		if err := d.prompt(context.Background(), q.prompt()); err != nil {
			d.mu.Lock()
			d.pend = slices.DeleteFunc(d.pend, func(p queuedMsg) bool { return p.item == q.item })
			d.mu.Unlock()
			return i, err
		}
	}
	return len(msgs), nil
}

func (d *claudeDriver) progressCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.progress
}

func (d *claudeDriver) dropPending() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var ids []string
	for _, q := range d.pend {
		ids = append(ids, q.item)
	}
	d.pend, d.lateAcks = nil, 0
	return ids
}

// replayed handles Claude Code's echo of a message it read.
func (d *claudeDriver) replayed(l claudeLine) {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(l.Message, &msg) != nil {
		return
	}
	var text string
	var blocks []claudeContent
	if json.Unmarshal(msg.Content, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		text = strings.Join(parts, "\n\n")
	} else {
		_ = json.Unmarshal(msg.Content, &text)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	d.mu.Lock()
	var read []string
	keep := d.pend[:0:0]
	exact := slices.IndexFunc(d.pend, func(q queuedMsg) bool { return strings.TrimSpace(q.prompt()) == text })
	for i, q := range d.pend {
		p := strings.TrimSpace(q.prompt())
		if i == exact || (exact < 0 && p != "" && strings.Contains(text, p)) {
			read = append(read, q.item)
		} else {
			keep = append(keep, q)
		}
	}
	d.pend = keep
	if len(read) > 0 {
		d.lateAcks += len(read)
		d.progress++
	}
	d.mu.Unlock()
	for _, id := range read {
		d.s.takenIn(id)
	}
	if len(read) > 0 {
		d.s.setStatus(StatusWorking, "Reading your message")
	}
}

func (d *claudeDriver) interrupt(ctx context.Context) error {
	return d.control(ctx, map[string]any{"subtype": "interrupt"}, nil)
}

func (d *claudeDriver) stopTask(ctx context.Context, id string) error {
	return d.control(ctx, map[string]any{"subtype": "stop_task", "task_id": id}, nil)
}

func (d *claudeDriver) configure(ctx context.Context, key, value string) error {
	switch key {
	case "model":
		return d.control(ctx, map[string]any{"subtype": "set_model", "model": value}, nil)
	case "mode":
		return d.control(ctx, map[string]any{"subtype": "set_permission_mode", "mode": value}, nil)
	case "effort":
		// Claude Code takes the effort at start; the next turn resumes with it.
		go d.stop()
		return nil
	}
	return fmt.Errorf("%w: %s", ErrBadRequest, key)
}

func (d *claudeDriver) answer(ctx context.Context, a Answer) error {
	d.mu.Lock()
	req, ok := d.requests[a.Request]
	delete(d.requests, a.Request)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: request is gone", ErrBadRequest)
	}
	var resp map[string]any
	if req.tool == "AskUserQuestion" {
		var input map[string]any
		_ = json.Unmarshal(req.input, &input)
		if input == nil {
			input = map[string]any{}
		}
		answers := map[string]string{}
		it, _ := d.s.item(a.Request)
		if it.Request != nil {
			for _, q := range it.Request.Questions {
				if v := a.Answers[q.ID]; len(v) > 0 {
					answers[q.Question] = strings.Join(v, ", ")
				}
			}
		}
		if len(answers) == 0 && a.Text == "" {
			resp = map[string]any{"behavior": "deny", "message": "The user dismissed the question."}
		} else {
			if len(answers) == 0 && it.Request != nil && len(it.Request.Questions) > 0 {
				answers[it.Request.Questions[0].Question] = a.Text
			}
			input["answers"] = answers
			resp = map[string]any{"behavior": "allow", "updatedInput": input}
		}
	} else {
		switch a.Choice {
		case "allow", "allow_always":
			resp = map[string]any{"behavior": "allow", "updatedInput": json.RawMessage(req.input)}
			if a.Choice == "allow_always" {
				resp["updatedPermissions"] = []map[string]any{{"type": "addRules", "behavior": "allow",
					"destination": "session", "rules": []map[string]string{{"toolName": req.tool}}}}
			}
		default:
			resp = map[string]any{"behavior": "deny", "message": declinedMessage(a)}
		}
	}
	return d.write(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": req.requestID, "response": resp}})
}

// declinedMessage tells the agent why an action was refused, and by whom.
func declinedMessage(a Answer) string {
	switch {
	case a.automatic && a.Text != "":
		return a.Text // says itself that Covey refused
	case a.Text != "":
		return "The user declined: " + a.Text
	}
	return "The user declined this action."
}

func (d *claudeDriver) stop() {
	d.wmu.Lock()
	if d.stdin != nil {
		_ = d.stdin.Close()
	}
	d.wmu.Unlock()
	if d.cmd == nil || d.cmd.Process == nil {
		return
	}
	stopProcess(d.cmd, d.closed)
}

func (d *claudeDriver) done() <-chan struct{} { return d.closed }

// exitReason says how the process ended (after done): its exit status and last error line.
func (d *claudeDriver) exitReason() string {
	if d.cmd == nil || d.cmd.ProcessState == nil {
		return ""
	}
	why := d.cmd.ProcessState.String()
	if tail := strings.TrimSpace(d.stderr.String()); tail != "" {
		why += ": " + lastLines(tail, 1)
	}
	return why
}

// --- reading the stream ---

type claudeLine struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Response  json.RawMessage `json:"response"`
	Message   json.RawMessage `json:"message"`
	Event     json.RawMessage `json:"event"`
	Parent    *string         `json:"parent_tool_use_id"`
	Model     string          `json:"model"`
	Mode      string          `json:"permissionMode"`
	Result    string          `json:"result"`
	IsError   bool            `json:"is_error"`
	Cost      float64         `json:"total_cost_usd"` // this process's total
	Usage     json.RawMessage `json:"usage"`          // this turn's
	// ModelUsage is this process's use per model, with each model's context window.
	ModelUsage map[string]struct {
		ContextWindow int64 `json:"contextWindow"`
	} `json:"modelUsage"`
	RateLimit json.RawMessage `json:"rate_limit_info"`
	Errors    []string        `json:"errors"`
	// Replay: a user message Claude Code echoes as it reads it (--replay-user-messages).
	Replay bool `json:"isReplay"`
	// compact_boundary: the context before and after a compaction.
	CompactMeta struct {
		Trigger    string `json:"trigger"`
		PreTokens  int64  `json:"pre_tokens"`
		PostTokens int64  `json:"post_tokens"`
	} `json:"compact_metadata"`
	// LocalCommand marks the output of a command Claude Code ran itself (/usage, /cost…).
	LocalCommand json.RawMessage `json:"local_command_run"`
	// api_retry: Claude retries a failed API request.
	Attempt     int             `json:"attempt"`
	MaxRetries  int             `json:"max_retries"`
	RetryDelay  float64         `json:"retry_delay_ms"`
	ErrorStatus *int            `json:"error_status"`
	ErrorKind   json.RawMessage `json:"error"`
	NoResponse  json.RawMessage `json:"no_response"` // the API sent nothing within the first-byte window
	// Background tasks and subagents (system task_* and background_tasks_changed).
	Tasks []struct {
		ID   string `json:"task_id"`
		Desc string `json:"description"`
		Type string `json:"task_type"`
	} `json:"tasks"`
	TaskID     string `json:"task_id"`
	ToolUseID  string `json:"tool_use_id"`
	Desc       string `json:"description"`
	AgentType  string `json:"subagent_type"`
	Background bool   `json:"is_backgrounded"`
	TaskType   string `json:"task_type"`
	Status     string `json:"status"`
	Summary    string `json:"summary"`
	Patch      struct {
		Status string `json:"status"`
	} `json:"patch"`
	// commands_changed: the full new slash-command list.
	Commands []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Hint        string `json:"argumentHint"`
	} `json:"commands"`
	// Notices: notification (text, priority), informational (content, level), model refusals
	// (content, fallback_model), permission_denied (message as a string), session_writes_lost.
	Text          string   `json:"text"`
	URL           string   `json:"url"`
	Priority      string   `json:"priority"`
	Content       string   `json:"content"`
	Level         string   `json:"level"`
	FallbackModel string   `json:"fallback_model"`
	OriginalModel string   `json:"original_model"`
	Trigger       string   `json:"trigger"` // why (model_fallback)
	Scope         string   `json:"scope"`   // "local": only a side question fell back
	ToolName      string   `json:"tool_name"`
	ErrorCode     string   `json:"error_code"`
	Lost          []string `json:"lost"`
}

func (d *claudeDriver) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var l claudeLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		d.handle(l)
	}
}

func (d *claudeDriver) handle(l claudeLine) {
	d.m.noteType(d.p.ID, "claude", l.Type)
	if l.Type == "system" {
		d.m.noteType(d.p.ID, "claude/system", l.Subtype)
	}
	switch l.Type {
	case "control_response":
		var r claudeControl
		if json.Unmarshal(l.Response, &r) == nil {
			d.mu.Lock()
			ch := d.waiting[r.ID]
			d.mu.Unlock()
			if ch != nil {
				ch <- r
			}
		}
	case "control_request":
		d.controlRequest(l)
	case "system":
		switch l.Subtype {
		case "tip", "offer", "alert", "warning", "notice", "announcement", "notification", "informational":
			if l.Level != "debug" && l.Level != "trace" {
				kind := l.Subtype
				if kind == "informational" || kind == "notification" {
					kind = l.Level
				}
				var message string
				_ = json.Unmarshal(l.Message, &message)
				d.s.cliNotice(kind, firstNonEmpty(l.Text, l.Content, message, l.Summary), l.URL)
			}
			return
		case "background_tasks_changed", "task_started", "task_updated", "task_notification":
			d.task(l)
			return
		case "api_retry":
			d.apiRetry(l)
			return
		}
		if l.Subtype == "init" {
			// Claude starts a turn by itself when background work it waited for ends.
			if st := d.s.Info().Status; st == StatusIdle || st == StatusSleeping {
				d.s.setStatus(StatusWorking, "Continuing after background work")
			}
			d.s.update(func(i *Info) {
				if l.SessionID != "" && i.NativeID != l.SessionID {
					i.NativeID = l.SessionID
					i.Terminal = terminalCommand(d.p, l.SessionID)
				}
				if l.Model != "" {
					i.Model = modelAlias(i.Models, l.Model, i.Model)
					// It names the model asked for; a switch shows with the reply.
					if sw := i.ModelSwitch; sw != nil && sw.Turn {
						i.chosenModel()
					}
					if i.ModelSwitch == nil {
						i.ResolvedModel = l.Model
					}
				}
				if l.Mode != "" && i.Mode != CoveyYOLO {
					i.Mode = l.Mode
				}
			})
		} else if l.Subtype == "compact_boundary" {
			text := "Conversation compacted"
			if m := l.CompactMeta; m.PreTokens > 0 && m.PostTokens > 0 {
				text = fmt.Sprintf("Conversation compacted: %s → %s tokens", shortCount(m.PreTokens), shortCount(m.PostTokens))
			}
			if l.CompactMeta.Trigger == "auto" {
				text += " (Claude Code's auto-compact)"
			}
			d.s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: text})
			d.s.forgetRequestsTold()
			if post := l.CompactMeta.PostTokens; post > 0 {
				d.s.update(func(i *Info) {
					if i.Usage != nil {
						i.Usage.ContextUsed = post
					}
				})
			}
		} else if l.Subtype == "status" && l.Status == "compacting" {
			d.s.setStatus(StatusWorking, "Compacting")
		} else if l.Subtype == "commands_changed" {
			cmds := make([]Command, 0, len(l.Commands))
			for _, c := range l.Commands {
				cmds = append(cmds, Command{Name: strings.TrimPrefix(c.Name, "/"), Description: c.Description, Hint: c.Hint})
			}
			d.s.update(func(i *Info) { i.Commands = cmds })
		} else if text := claudeNotice(l); text != "" {
			if why, turn, ok := claudeSwitch(l); ok {
				d.s.update(func(i *Info) { i.switchModel(l.OriginalModel, l.FallbackModel, why, turn) })
			}
			d.s.cliNotice("warning", text, "")
		}
	case "stream_event":
		if l.Parent == nil || *l.Parent == "" {
			d.replying()
			d.streamEvent(l.Event)
		}
	case "assistant":
		if l.Parent == nil || *l.Parent == "" {
			d.replying()
		}
		d.assistant(l)
	case "user":
		if l.Replay {
			d.replayed(l)
			return
		}
		d.userMessage(l)
	case "rate_limit_event":
		if limits := parseEventLimits(l.RateLimit); len(limits) > 0 {
			d.s.update(func(i *Info) { i.Limits = mergeLimits(i.Limits, limits) })
			d.m.noteLimits(d.p, d.s.Info().Account, limits)
		}
	case "result":
		d.mu.Lock()
		d.blocks = map[int]string{}
		d.streamed = map[string]bool{}
		used := d.turnUse
		d.turnOut, d.turnEst, d.shownOut, d.turnUse = nil, nil, 0, nil
		netFail := d.netFail
		d.netFail = ""
		// Messages Claude read but has not answered, or has not read yet, start its next turn.
		follow := len(d.pend) > 0 || d.lateAcks > 0
		d.lateAcks = 0
		d.mu.Unlock()
		d.clearAgentRetry()
		var u claudeUsage
		_ = json.Unmarshal(l.Usage, &u)
		if len(used) > 0 {
			// Count what each request used: the result's input misses most cache reads of a
			// turn with several requests. Streamed output counts can stop short of the final
			// one, so the larger output wins.
			var sum claudeUsage
			for _, x := range used {
				sum.In += x.In
				sum.Cache += x.Cache
				sum.New += x.New
				sum.Out += x.Out
			}
			sum.Out = max(sum.Out, u.Out)
			u = sum
		}
		d.mu.Lock()
		cost, model := d.costBase+l.Cost, d.model
		d.mu.Unlock()
		window := int64(0)
		if m, ok := l.ModelUsage[model]; ok {
			window = m.ContextWindow
		} else {
			for _, m := range l.ModelUsage {
				window = max(window, m.ContextWindow)
			}
		}
		d.s.update(func(i *Info) {
			if i.Usage == nil {
				i.Usage = &Usage{}
			}
			if l.Cost > 0 {
				i.Usage.CostUSD = cost
			}
			i.Usage.InputTokens += u.In + u.Cache + u.New
			i.Usage.CacheReadTokens += u.Cache
			i.Usage.CacheWriteTokens += u.New
			i.Usage.OutputTokens += u.Out
			if window > 0 {
				i.Usage.ContextSize = window
			}
		})
		errText := ""
		if l.IsError || (l.Subtype != "" && l.Subtype != "success") {
			errText = strings.TrimSpace(l.Result)
			if errText == "" && len(l.Errors) > 0 {
				errText = strings.Join(l.Errors, "; ")
			}
			if errText == "" && l.Subtype == "error_during_execution" {
				errText = "" // an interrupt ends the turn this way
			}
			if strings.Contains(errText, "Not logged in") {
				errText += ". Sign in once with claude on this device, or set the command Covey runs (a login wrapper) in agentchat/providers.json."
			}
		}
		if netFail != "" {
			errText = netFail // Covey stopped the turn: no connection
		}
		d.m.turnEnded(d.s, errText, follow)
		d.mu.Lock()
		key := firstNonEmpty(model, "?") // the model may be unknown yet
		ask := key != d.compactFor
		if ask {
			d.compactFor = key
		}
		d.mu.Unlock()
		if ask {
			go d.readCompactPoint()
		}
	}
}

// readCompactPoint asks Claude Code where it compacts this chat by itself. It
// answers from its own settings (no model call); the reader goroutine must not wait for it.
func (d *claudeDriver) readCompactPoint() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var r struct {
		Max       int64 `json:"maxTokens"`
		Ahead     int64 `json:"autoWindowAhead"`
		Threshold int64 `json:"autoCompactThreshold"`
		Enabled   *bool `json:"isAutoCompactEnabled"`
	}
	if d.control(ctx, map[string]any{"subtype": "get_context_usage"}, &r) != nil {
		d.mu.Lock()
		d.compactFor = "" // try again after the next turn
		d.mu.Unlock()
		return
	}
	at := claudeCompactPoint(r.Max, r.Ahead, r.Threshold, r.Enabled == nil || *r.Enabled)
	size, limited := r.Max, d.s.Info().CompactLimit > 0
	if u := d.s.Info().Usage; u != nil && (size <= 0 || limited && u.ContextSize > size) {
		size = u.ContextSize // with a limit, Claude Code reports the limited window as the model's
	}
	if !limited {
		d.m.rememberCompactPoint(d.p.ID, size, at)
	}
	d.s.update(func(i *Info) {
		var u Usage
		if i.Usage != nil {
			u = *i.Usage
		}
		u.ContextCompactAt = at
		if size > 0 {
			u.ContextSize = size
		}
		i.Usage = &u
	})
}

// claudeCompactPoint is the context size at which Claude Code compacts by itself:
// its auto window when it has one, else its threshold, and 0 when auto-compact is off.
func claudeCompactPoint(max, ahead, threshold int64, enabled bool) int64 {
	switch {
	case !enabled:
		return 0
	case ahead > 0 && (max == 0 || ahead < max):
		return ahead
	case threshold > 0 && (max == 0 || threshold < max):
		return threshold
	}
	return 0
}

// claudeNotice is the text a system message shows in the chat, or "" for one that shows nothing.
func claudeNotice(l claudeLine) string {
	switch l.Subtype {
	case "model_refusal_fallback":
		return firstNonEmpty(strings.TrimSpace(l.Content), "The model refused; Claude Code switched to "+l.FallbackModel)
	case "model_fallback", "model_consent_fallback":
		if l.FallbackModel == "" {
			return strings.TrimSpace(l.Content)
		}
		return firstNonEmpty(strings.TrimSpace(l.Content), "Claude Code switched to "+l.FallbackModel)
	case "model_refusal_no_fallback":
		return firstNonEmpty(strings.TrimSpace(l.Content), "The model refused this request")
	case "permission_denied":
		var msg string
		_ = json.Unmarshal(l.Message, &msg)
		return firstNonEmpty(strings.TrimSpace(msg), "Claude Code denied "+l.ToolName)
	case "session_writes_lost":
		return "Claude Code could not save " + strings.Join(l.Lost, " and ") + " (" + l.ErrorCode + "): the disk is full"
	}
	return ""
}

// streamEvent applies a partial message (Anthropic streaming events) for live text.
func (d *claudeDriver) streamEvent(raw json.RawMessage) {
	var ev struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		Block struct {
			Type string `json:"type"`
		} `json:"content_block"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
			JSON     string `json:"partial_json"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch ev.Type {
	case "message_start":
		d.clearAgentRetry()
		d.mu.Lock()
		d.msgSeq++
		d.blocks = map[int]string{}
		d.curMsg = ev.Message.ID
		d.mu.Unlock()
	case "content_block_start":
		kind := ""
		switch ev.Block.Type {
		case "text":
			kind = KindText
		case "thinking":
			kind = KindThought
		}
		if kind != "" {
			d.mu.Lock()
			d.blocks[ev.Index] = fmt.Sprintf("c%d-%d-%s", d.msgSeq, ev.Index, newID()[:6])
			if d.curMsg != "" {
				d.streamed[d.curMsg] = true
			}
			d.mu.Unlock()
		}
		if ev.Block.Type == "thinking" {
			d.s.setStatus(StatusWorking, "Thinking")
		}
	case "content_block_delta":
		d.countStreamed(len(ev.Delta.Text) + len(ev.Delta.Thinking) + len(ev.Delta.JSON))
		d.mu.Lock()
		id := d.blocks[ev.Index]
		d.mu.Unlock()
		if id == "" {
			return
		}
		switch ev.Delta.Type {
		case "text_delta":
			d.s.appendText(id, KindText, ev.Delta.Text)
		case "thinking_delta":
			d.s.appendText(id, KindThought, ev.Delta.Thinking)
		}
	case "content_block_stop":
		d.mu.Lock()
		id := d.blocks[ev.Index]
		d.mu.Unlock()
		if id != "" {
			d.s.finishStreaming(id)
		}
	}
}

// agentRetryOffline is how many of Claude's retries without any answer from its API (no
// connection) Covey waits before it ends the turn, so the chat says so and offers Retry now
// instead of spinning through Claude's ten retries for minutes.
const agentRetryOffline = 3

// apiRetry shows Claude's retry of a failed API request, and ends the turn when the API cannot
// be reached at all.
func (d *claudeDriver) apiRetry(l claudeLine) {
	offline := l.ErrorStatus == nil || *l.ErrorStatus == 0
	d.mu.Lock()
	waited := time.Since(d.heard)
	silent := offline && (len(l.NoResponse) > 0 && string(l.NoResponse) != "null" || !d.heard.IsZero() && waited >= silentRequest)
	d.heard = time.Now()
	d.mu.Unlock()
	why := claudeRetryWhy(l, silent)
	at := time.Now().Add(time.Duration(l.RetryDelay) * time.Millisecond).UnixMilli()
	d.s.update(func(i *Info) {
		i.AgentRetry, i.AgentRetryMax, i.AgentRetryAt, i.AgentRetryWhy = l.Attempt, l.MaxRetries, at, why
		i.TurnRetries++
		i.RetryNote = fmt.Sprintf("%s at %s (try %d of %d)", why, time.Now().UTC().Format("15:04:05Z"), l.Attempt, l.MaxRetries)
	})
	if !offline || l.Attempt < agentRetryOffline {
		return
	}
	d.mu.Lock()
	first := d.netFail == ""
	if first {
		d.netFail = fmt.Sprintf("Connection lost: Claude's API could not be reached (%d tries)", l.Attempt)
		if silent {
			d.netFail = fmt.Sprintf("Request timed out: Claude's API did not answer (%d tries)", l.Attempt)
		}
	}
	d.mu.Unlock()
	if first {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = d.interrupt(ctx)
		}()
	}
}

// silentRequest is how long a request ran without an answer before its failure counts as the
// API staying silent. A lost connection fails sooner; both arrive without an HTTP status.
const silentRequest = 45 * time.Second

// claudeRetryWhy says in a few words why a request failed: the HTTP status, no connection, or
// (silent) no answer over a connection that may be fine.
func claudeRetryWhy(l claudeLine, silent bool) string {
	var kind string
	_ = json.Unmarshal(l.ErrorKind, &kind)
	kind = strings.ReplaceAll(kind, "_", " ")
	switch {
	case silent:
		return "no answer from the service"
	case l.ErrorStatus == nil || *l.ErrorStatus == 0:
		return "no connection"
	case *l.ErrorStatus == 529:
		return "overloaded (529)"
	case kind != "" && kind != "unknown":
		return fmt.Sprintf("%s (%d)", kind, *l.ErrorStatus)
	}
	return fmt.Sprintf("HTTP %d", *l.ErrorStatus)
}

func (d *claudeDriver) clearAgentRetry() {
	if d.s.Info().AgentRetry == 0 {
		return
	}
	d.s.update(func(i *Info) { i.AgentRetry, i.AgentRetryMax, i.AgentRetryAt, i.AgentRetryWhy = 0, 0, 0, "" })
}

// countStreamed adds streamed characters to the running message, so the turn's tokens count up
// while Claude thinks and writes, as its terminal does, instead of only when a message is
// complete (a long thought showed a few hundred tokens for minutes).
func (d *claudeDriver) countStreamed(chars int) {
	if chars == 0 || d.s == nil {
		return
	}
	d.mu.Lock()
	if d.turnEst == nil {
		d.turnEst = map[string]int{}
	}
	d.turnEst[d.curMsg] += chars
	total := d.turnTokensLocked()
	show := total >= d.shownOut+10
	if show {
		d.shownOut = total
	}
	d.mu.Unlock()
	if show {
		d.s.update(func(i *Info) { i.TurnTokens = max(i.TurnTokens, total) })
	}
}

// turnTokensLocked is the turn's output: each message's reported tokens, or about four
// characters a token for one still streaming.
func (d *claudeDriver) turnTokensLocked() int64 {
	var total int64
	for id, n := range d.turnOut {
		total += max(n, int64(d.turnEst[id]/4))
	}
	for id, c := range d.turnEst {
		if _, ok := d.turnOut[id]; !ok {
			total += int64(c / 4)
		}
	}
	return total
}

type claudeContent struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// assistant handles a complete assistant message: text that was not streamed, and tool calls.
// shortCount writes a token count as 3.3k or 1.2M.
func shortCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// localCommand reports whether an assistant message is a command's output, not the model's.
func localCommand(l claudeLine) bool {
	v := strings.TrimSpace(string(l.LocalCommand))
	return v != "" && v != "null" && v != "false"
}

// claudeUsage is one request's tokens (or a sum of them).
type claudeUsage struct {
	In    int64 `json:"input_tokens"`
	Cache int64 `json:"cache_read_input_tokens"`
	New   int64 `json:"cache_creation_input_tokens"`
	Out   int64 `json:"output_tokens"`
}

func (d *claudeDriver) assistant(l claudeLine) {
	var msg struct {
		ID      string          `json:"id"`
		Content []claudeContent `json:"content"`
		Model   string          `json:"model"`
		Usage   claudeUsage     `json:"usage"`
	}
	if json.Unmarshal(l.Message, &msg) != nil {
		return
	}
	sub := l.Parent != nil && *l.Parent != ""
	if u := msg.Usage; msg.ID != "" && u.In+u.Cache+u.New+u.Out > 0 {
		// A message comes once per content block; its usage only grows.
		d.mu.Lock()
		if d.turnUse == nil {
			d.turnUse = map[string]claudeUsage{}
		}
		was := d.turnUse[msg.ID]
		d.turnUse[msg.ID] = claudeUsage{In: max(was.In, u.In), Cache: max(was.Cache, u.Cache), New: max(was.New, u.New), Out: max(was.Out, u.Out)}
		d.mu.Unlock()
	}
	if u := msg.Usage; !sub && u.In+u.Cache+u.New > 0 {
		// The context is what the latest request sent plus what it wrote.
		d.mu.Lock()
		if msg.Model != "" {
			d.model = msg.Model
		}
		// The window and auto-compact point used to arrive only with the turn's result, so a
		// long first turn showed no context gauge on any device. Ask as soon as the model is
		// known; a failed reading retries at most once a minute.
		ask := d.model != "" && d.model != d.compactFor && time.Since(d.compactTried) > time.Minute
		if ask {
			d.compactFor, d.compactTried = d.model, time.Now()
		}
		d.mu.Unlock()
		d.s.update(func(i *Info) {
			if msg.Model != "" && msg.Model != "<synthetic>" {
				i.claudeAnswered(msg.Model)
			}
			if i.Usage == nil {
				i.Usage = &Usage{}
			}
			i.Usage.ContextUsed = u.In + u.Cache + u.New + u.Out
		})
		if ask {
			go d.readCompactPoint()
		}
	}
	if msg.ID != "" && msg.Usage.Out > 0 && !sub {
		// The turn's output so far (the totals come with the result).
		d.mu.Lock()
		if d.turnOut == nil {
			d.turnOut = map[string]int64{}
		}
		d.turnOut[msg.ID] = max(d.turnOut[msg.ID], msg.Usage.Out)
		total := d.turnTokensLocked()
		d.shownOut = max(d.shownOut, total)
		d.mu.Unlock()
		d.s.update(func(i *Info) { i.TurnTokens = max(i.TurnTokens, total) })
	}
	d.mu.Lock()
	streamed := msg.ID != "" && d.streamed[msg.ID]
	d.mu.Unlock()
	for _, c := range msg.Content {
		switch c.Type {
		case "text", "thinking":
			if sub {
				if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
					d.s.upsert(Item{ID: "a-" + newID(), Kind: KindText, Text: c.Text, Parent: "t-" + *l.Parent})
				}
				continue
			}
			if streamed {
				continue // already shown live
			}
			kind, text := KindText, c.Text
			if c.Type == "thinking" {
				kind, text = KindThought, c.Thinking
			} else if localCommand(l) && strings.TrimSpace(text) != "" {
				// Claude Code's own command output is laid out in columns.
				text = "```text\n" + strings.Trim(text, "\n") + "\n```"
			}
			if strings.TrimSpace(text) != "" {
				d.s.upsert(Item{ID: "a-" + newID(), Kind: kind, Text: text})
			}
		case "tool_use":
			if c.Name == "AskUserQuestion" {
				continue // shown as a question when Claude asks for it
			}
			id := "t-" + c.ID
			d.mu.Lock()
			d.tools[c.ID] = id
			d.mu.Unlock()
			t := claudeTool(c.Name, c.Input)
			t.Status = "running"
			it := Item{ID: id, Kind: KindTool, Tool: &t}
			if sub {
				it.Parent = "t-" + *l.Parent
			}
			if t.Kind == "agent" && (c.Name == "Task" || c.Name == "Agent") {
				var in struct {
					Type       string `json:"subagent_type"`
					Background bool   `json:"run_in_background"`
				}
				_ = json.Unmarshal(c.Input, &in)
				it.Agent = &SubAgent{Type: in.Type, Status: "running", Background: in.Background}
			}
			d.s.upsert(it)
			if t.Kind == "agent" && c.Name == "TodoWrite" {
				d.todo(c.Input)
			}
			if !sub {
				d.s.setStatus(StatusWorking, t.Title)
				// Claude reads messages sent meanwhile when this tool's result comes in.
				d.m.gatherQueued(d.s)
			}
		}
	}
}

// replying notes that Claude is answering: the messages it read are being answered.
func (d *claudeDriver) replying() {
	d.mu.Lock()
	d.lateAcks = 0
	d.progress++
	d.heard = time.Now()
	d.mu.Unlock()
}

// task follows Claude's background tasks (shells and subagents): how many still run, and each
// subagent's state on its agent tool item.
func (d *claudeDriver) task(l claudeLine) {
	switch l.Subtype {
	case "background_tasks_changed":
		d.mu.Lock()
		tasks := make([]BackgroundTask, 0, len(l.Tasks))
		for _, t := range l.Tasks {
			bt, ok := d.bgTasks[t.ID]
			if !ok {
				bt = BackgroundTask{ID: t.ID, Name: clipN(firstNonEmpty(t.Desc, "background task"), 80), Since: time.Now().UnixMilli(), Kind: helperKind(t.Type)}
				d.bgTasks[t.ID] = bt
			}
			tasks = append(tasks, bt)
		}
		d.mu.Unlock()
		d.s.setBackground(tasks)
		return
	}
	d.mu.Lock()
	if l.ToolUseID != "" && l.TaskID != "" {
		d.tools["task:"+l.TaskID] = "t-" + l.ToolUseID
	}
	if l.Subtype == "task_started" && l.TaskID != "" {
		name := firstNonEmpty(l.Desc, l.AgentType, l.TaskType, "background task")
		since := time.Now().UnixMilli()
		if old, ok := d.bgTasks[l.TaskID]; ok {
			since = old.Since
		}
		d.bgTasks[l.TaskID] = BackgroundTask{ID: l.TaskID, Name: clipN(name, 80), Since: since, Kind: helperKind(l.TaskType)}
	}
	id := d.tools["task:"+l.TaskID]
	d.mu.Unlock()
	if id == "" {
		return
	}
	status := ""
	switch l.Subtype {
	case "task_started":
		status = "running"
	case "task_updated":
		status = l.Patch.Status
	case "task_notification":
		status = l.Status
	}
	status = map[string]string{"completed": "done", "failed": "failed", "killed": "failed", "stopped": "failed", "running": "running"}[status]
	d.s.modify(id, func(it *Item) {
		if it.Agent == nil {
			it.Agent = &SubAgent{}
		}
		if l.AgentType != "" {
			it.Agent.Type = l.AgentType
		}
		if l.Subtype == "task_started" {
			it.Agent.Background, it.Agent.Task = l.Background, l.TaskID
		}
		if status != "" {
			it.Agent.Status = status
		}
		if l.Summary != "" {
			it.Agent.Summary = clipN(l.Summary, 2000)
		}
	})
}

// userMessage handles tool results.
func (d *claudeDriver) userMessage(l claudeLine) {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(l.Message, &msg) != nil {
		return
	}
	var blocks []claudeContent
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return
	}
	if l.Parent == nil || *l.Parent == "" {
		d.mu.Lock()
		d.heard = time.Now() // the next request starts with these results
		d.mu.Unlock()
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		d.mu.Lock()
		id := d.tools[b.ToolUseID]
		d.mu.Unlock()
		if id == "" {
			continue
		}
		out := toolResultText(b.Content)
		d.s.modify(id, func(it *Item) {
			if it.Tool == nil {
				return
			}
			it.Tool.Output = clip(out)
			switch {
			case strings.Contains(out, "declined") || strings.Contains(out, "doesn't want to proceed"):
				it.Tool.Status = "declined"
			case b.IsError:
				it.Tool.Status = "failed"
			default:
				it.Tool.Status = "done"
			}
		})
	}
	d.s.mu.Lock()
	waiting := d.s.info.Status == StatusWaiting
	d.s.mu.Unlock()
	if !waiting {
		d.s.setStatus(StatusWorking, "Thinking")
	}
}

func (d *claudeDriver) todo(input json.RawMessage) {
	var in struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(input, &in) != nil || len(in.Todos) == 0 {
		return
	}
	steps := make([]PlanStep, 0, len(in.Todos))
	for _, t := range in.Todos {
		steps = append(steps, PlanStep{Text: t.Content, Status: t.Status})
	}
	d.s.upsert(Item{ID: "plan-" + d.s.info.ID, Kind: KindPlan, Plan: steps})
}

// controlRequest handles can_use_tool: a permission or AskUserQuestion.
func (d *claudeDriver) controlRequest(l claudeLine) {
	var req struct {
		Subtype   string          `json:"subtype"`
		Tool      string          `json:"tool_name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Reason    string          `json:"decision_reason"`
		Desc      string          `json:"description"`
	}
	if json.Unmarshal(l.Request, &req) != nil {
		return
	}
	if req.Subtype != "can_use_tool" {
		_ = d.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": l.RequestID, "error": "not supported by Covey"}})
		return
	}
	id := "r-" + l.RequestID
	d.mu.Lock()
	d.requests[id] = claudeRequest{requestID: l.RequestID, tool: req.Tool, input: req.Input}
	d.mu.Unlock()
	if req.Tool == "AskUserQuestion" {
		var in struct {
			Questions []struct {
				Question string    `json:"question"`
				Header   string    `json:"header"`
				Multi    bool      `json:"multiSelect"`
				Options  []QOption `json:"options"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(req.Input, &in)
		r := &Request{Kind: "question", Title: "Claude has a question"}
		for i, q := range in.Questions {
			r.Questions = append(r.Questions, Question{ID: fmt.Sprint(i), Header: q.Header, Question: q.Question,
				Options: q.Options, Multi: q.Multi, Other: true})
		}
		if len(r.Questions) == 1 {
			r.Title = r.Questions[0].Question
		}
		d.m.openRequest(d.s, Item{ID: id, Request: r})
		return
	}
	t := claudeTool(req.Tool, req.Input)
	r := &Request{Kind: "permission", Title: "Allow " + t.Title + "?", Detail: t.Input, Diffs: t.Diffs,
		Choices: []Choice{{ID: "allow", Label: "Allow once", Kind: "allow"},
			{ID: "allow_always", Label: "Allow " + req.Tool + " for this chat", Kind: "allow_always"},
			{ID: "deny", Label: "Deny", Kind: "deny"}}}
	if req.Reason != "" {
		r.Detail = strings.TrimSpace(r.Detail + "\n" + req.Reason)
	}
	r.tool, r.input = req.Tool, req.Input
	d.m.openRequest(d.s, Item{ID: id, Request: r})
}

// claudeTool describes a Claude Code tool call.
func claudeTool(name string, input json.RawMessage) Tool {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	t := Tool{Name: name, Title: name, Kind: "other"}
	switch name {
	case "Bash":
		t.Kind, t.Input = "exec", str("command")
		t.Title = firstNonEmpty(str("description"), "Run a command")
	case "Read":
		t.Kind, t.Input, t.Title = "read", str("file_path"), "Read "+baseName(str("file_path"))
	case "Write":
		t.Kind, t.Input, t.Title = "edit", str("file_path"), "Write "+baseName(str("file_path"))
		t.Diffs = []Diff{diffOf(str("file_path"), nil, str("content"))}
	case "Edit", "MultiEdit":
		t.Kind, t.Input, t.Title = "edit", str("file_path"), "Edit "+baseName(str("file_path"))
		if name == "Edit" {
			old := str("old_string")
			t.Diffs = []Diff{diffOf(str("file_path"), &old, str("new_string"))}
		}
	case "NotebookEdit":
		t.Kind, t.Input, t.Title = "edit", str("notebook_path"), "Edit "+baseName(str("notebook_path"))
	case "Glob", "Grep":
		t.Kind, t.Input = "search", firstNonEmpty(str("pattern"), str("query"))
		t.Title = "Search " + t.Input
	case "WebFetch":
		t.Kind, t.Input, t.Title = "fetch", str("url"), "Fetch "+str("url")
	case "WebSearch":
		t.Kind, t.Input, t.Title = "fetch", str("query"), "Search the web: "+str("query")
	case "Task", "Agent":
		t.Kind, t.Input, t.Title = "agent", str("prompt"), "Agent: "+firstNonEmpty(str("description"), "task")
	case "TodoWrite":
		t.Kind, t.Title = "agent", "Update the plan"
	case "ExitPlanMode":
		t.Kind, t.Input, t.Title = "other", str("plan"), "Plan ready"
	default:
		if len(input) > 0 && string(input) != "{}" {
			t.Input = clipN(string(input), 600)
		}
	}
	return t
}

func diffOf(path string, old *string, new string) Diff {
	patch := unifiedDiff(path, old, new)
	d := Diff{Path: path, Patch: clip(patch)}
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			d.Added++
		case strings.HasPrefix(line, "-"):
			d.Gone++
		}
	}
	return d
}

func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return ""
}

// modelAlias maps a resolved model ID back to the alias the agent listed.
func modelAlias(models []Option, resolved, current string) string {
	if current != "" {
		return current
	}
	for _, m := range models {
		if m.ID == resolved {
			return m.ID
		}
	}
	return resolved
}

func filterEnv(env []string, drop ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !contains(drop, k) {
			out = append(out, kv)
		}
	}
	return out
}

func firstNonEmpty(v ...string) string { return fileutil.FirstNonEmpty(v...) }

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func clip(s string) string { return clipN(s, maxOutput) }

func clipN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// tailBuffer keeps the end of an agent's stderr for error messages.
type tailBuffer struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	t.mu.Unlock()
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
