// Codex driver: runs `codex app-server` and maps its threads, turns, items, approvals and questions onto a Covey chat.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// codexModes are Covey's names for Codex's approval and sandbox presets.
var codexModes = []Option{
	{ID: "read-only", Name: "Read only", Description: "Read files; ask before any change"},
	{ID: "auto", Name: "Auto", Description: "Work in this folder; ask before leaving it or using the network"},
	{ID: "ask", Name: "Ask", Description: "Ask before commands that are not known safe"},
	{ID: "yolo", Name: "YOLO", Description: "Full access, never ask"},
}

func codexPolicy(mode string) (approval string, sandboxMode string, sandboxPolicy map[string]any) {
	switch mode {
	case "read-only":
		return "on-request", "read-only", map[string]any{"type": "readOnly"}
	case "ask":
		return "untrusted", "workspace-write", map[string]any{"type": "workspaceWrite"}
	case "yolo", CoveyYOLO:
		return "never", "danger-full-access", map[string]any{"type": "dangerFullAccess"}
	default:
		return "on-request", "workspace-write", map[string]any{"type": "workspaceWrite"}
	}
}

type codexDriver struct {
	m *Manager
	s *Session
	p Provider

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	rpc    *rpcConn
	closed chan struct{}
	stderr *tailBuffer

	mu       sync.Mutex
	threadID string
	turnID   string
	pending  map[string]codexPending // item ID → server request
	live     bool                    // a turn runs
	// compactLimit is the login's model_auto_compact_token_limit, 0 when unset.
	compactLimit int64
	compactOwn   int64 // the owner's limit this process started with (compactlimit.go)
}

type codexPending struct {
	id           json.RawMessage
	method       string
	confirmation map[string]bool
}

// projectConfigRE finds the file of Codex's "Ignored unsupported project-local config keys in
// <file>: …" warning.
var projectConfigRE = regexp.MustCompile(`project-local config keys in (/[^:]+\.toml):`)

// ownConfigWarning reports a warning about a "project-local" config that is the sign-in's own
// user config: a chat in the home folder finds ~/.codex/config.toml as that folder's project
// config, while a Covey sign-in's CODEX_HOME links its config.toml to the same file. Codex
// already applies it as the user config, so the warning is wrong.
func (d *codexDriver) ownConfigWarning(summary string) bool {
	m := projectConfigRE.FindStringSubmatch(summary)
	if m == nil {
		return false
	}
	// Codex sends this right after initialize, before start() has stored the process, so the
	// sign-in's folder comes from the provider the process is launched with.
	homes := []string{d.p.Env["CODEX_HOME"]}
	if d.cmd != nil {
		homes = append(homes, envValue(d.cmd.Env, "CODEX_HOME"))
	}
	if h := d.m.home(); h != "" {
		homes = append(homes, filepath.Join(h, ".codex"))
	}
	if h, err := os.UserHomeDir(); err == nil {
		homes = append(homes, filepath.Join(h, ".codex"))
	}
	warned, err := os.Stat(m[1])
	if err != nil {
		return false
	}
	for _, home := range homes {
		if home == "" {
			continue
		}
		if own, err := os.Stat(filepath.Join(home, "config.toml")); err == nil && os.SameFile(warned, own) {
			return true
		}
	}
	return false
}

const minCodexProjectDocMaxBytes = 65536

// codexThreadConfig raises Codex's 32 KiB default project_doc_max_bytes to 64 KiB when the
// user's config leaves it below that, so shared global + project AGENTS.md files are not cut off.
func codexThreadConfig(current int, compactAt int64) map[string]any {
	cfg := map[string]any{}
	if current > 0 && current < minCodexProjectDocMaxBytes {
		cfg["project_doc_max_bytes"] = minCodexProjectDocMaxBytes
	}
	if compactAt > 0 {
		cfg["model_auto_compact_token_limit"] = compactAt
	}
	if len(cfg) == 0 {
		return nil
	}
	return cfg
}

func newCodexDriver(m *Manager, s *Session, p Provider) *codexDriver {
	return &codexDriver{m: m, s: s, p: p, closed: make(chan struct{}), stderr: &tailBuffer{max: 4096},
		pending: map[string]codexPending{}}
}

// startCodex launches `codex app-server` and completes its handshake.
func startCodex(ctx context.Context, m *Manager, p Provider, dir string, stderr io.Writer,
	onRequest func(json.RawMessage, string, json.RawMessage), onNotify func(string, json.RawMessage)) (*exec.Cmd, io.WriteCloser, *rpcConn, chan struct{}, error) {
	cmd, stdin, conn, closed, err := launchRPC(m, p, dir, stderr, onRequest, onNotify)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := conn.Call(ctx, "initialize", map[string]any{"clientInfo": map[string]string{"name": "covey", "title": "Covey", "version": "1"}}, nil); err != nil {
		_ = killGroup(cmd, true)
		return nil, nil, nil, nil, err
	}
	_ = conn.Notify("initialized", nil)
	return cmd, stdin, conn, closed, nil
}

type codexModel struct {
	Availability *struct{ Message string }                `json:"availabilityNux"`
	Upgrade      *struct{ UpgradeCopy, ModelLink string } `json:"upgradeInfo"`
	ID           string                                   `json:"id"`
	DisplayName  string                                   `json:"displayName"`
	Description  string                                   `json:"description"`
	Hidden       bool                                     `json:"hidden"`
	IsDefault    bool                                     `json:"isDefault"`
	Efforts      []struct {
		Effort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
	DefaultEffort string   `json:"defaultReasoningEffort"`
	Inputs        []string `json:"inputModalities"`
}

// codexModelList is what a Codex sign-in offers: options without the hidden ones, and its default.
type codexModelList struct {
	data          []codexModel
	options       []Option
	offered       map[string]bool
	model, effort string
}

func codexModels(ctx context.Context, conn *rpcConn) (codexModelList, error) {
	var res struct {
		Data []codexModel `json:"data"`
	}
	err := conn.Call(ctx, "model/list", map[string]any{}, &res)
	l := codexModelList{data: res.Data, offered: map[string]bool{}}
	for _, m := range res.Data {
		l.offered[m.ID] = true
		if m.Hidden {
			continue
		}
		o := Option{ID: m.ID, Name: m.DisplayName, Description: m.Description,
			NoImages: m.Inputs != nil && !slices.Contains(m.Inputs, "image")}
		for _, e := range m.Efforts {
			o.Efforts = append(o.Efforts, e.Effort)
		}
		l.options = append(l.options, o)
		if m.IsDefault {
			l.model, l.effort = m.ID, m.DefaultEffort
		}
	}
	return l, err
}

func (d *codexDriver) start(ctx context.Context) error {
	info := d.s.Info()
	cmd, stdin, conn, closed, err := startCodex(ctx, d.m, d.p, info.Cwd, d.s.cliStderr(d.stderr), d.onRequest, d.onNotify)
	if err != nil {
		return d.exitError(err)
	}
	d.cmd, d.stdin, d.rpc = cmd, stdin, conn
	d.s.setProcRoot(cmd)
	go func() { <-closed; close(d.closed) }()

	list, _ := codexModels(ctx, d.rpc)
	var conf struct {
		Config struct {
			CompactLimit       int64 `json:"model_auto_compact_token_limit"`
			ProjectDocMaxBytes int   `json:"project_doc_max_bytes"`
			TUI                struct {
				ModelAvailabilityNux map[string]int `json:"model_availability_nux"`
			} `json:"tui"`
		} `json:"config"`
	}
	if d.rpc.Call(ctx, "config/read", map[string]any{"cwd": info.Cwd}, &conf) == nil {
		d.mu.Lock()
		d.compactLimit = conf.Config.CompactLimit
		d.mu.Unlock()
	}
	if d.compactOwn = info.CompactLimit; d.compactOwn > 0 {
		d.mu.Lock()
		d.compactLimit = d.compactOwn
		d.mu.Unlock()
	}
	opts, offered, defModel, defEffort := list.options, list.offered, list.model, list.effort
	mode := info.Mode
	if mode == "" {
		mode = "auto"
	}
	approval, sandbox, _ := codexPolicy(mode)
	params := map[string]any{"cwd": info.Cwd, "approvalPolicy": approval, "sandbox": sandbox}
	if cfg := codexThreadConfig(conf.Config.ProjectDocMaxBytes, d.compactOwn); cfg != nil {
		params["config"] = cfg
	}
	if info.Model != "" {
		params["model"] = info.Model
	}
	var res struct {
		Model  string `json:"model"`
		Effort string `json:"reasoningEffort"`
		Thread struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Turns []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"turns"`
		} `json:"thread"`
	}
	if info.NativeID != "" {
		params["threadId"] = info.NativeID
		load, opening := d.s.nativeHistory()
		params["excludeTurns"] = !load
		err = d.rpc.Call(ctx, "thread/resume", params, &res)
		if err == nil && load {
			for _, t := range res.Thread.Turns {
				for _, raw := range t.Items {
					d.item(raw, true, true)
				}
			}
			if opening != "" {
				d.s.moveToEnd(opening, true)
			}
		}
	} else {
		err = d.rpc.Call(ctx, "thread/start", params, &res)
	}
	if err != nil {
		return d.exitError(err)
	}
	d.mu.Lock()
	d.threadID = res.Thread.ID
	d.mu.Unlock()
	// A login's config.toml can name a model its plan does not offer (a free ChatGPT plan, or
	// a profile copied from another account); every turn would then fail. Without a model
	// chosen for the chat, use the login's own default instead.
	if info.Model == "" && res.Model != "" && len(offered) > 0 && !offered[res.Model] {
		if pick := firstNonEmpty(defModel, firstOptionID(opts)); pick != "" {
			d.s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Codex's configured model " + res.Model +
				" is not offered for this sign-in; using " + pick + "."})
			// Keep the effort the owner configured (model_reasoning_effort) when the stand-in
			// model offers it: the stand-in's own default (often high) made every turn slower
			// than the same login in the CLI.
			effort := codexStandInEffort(opts, pick, res.Effort, defModel, defEffort)
			res.Model, res.Effort = pick, effort
		}
	}
	if info.NativeID == "" {
		activeModel := firstNonEmpty(info.Model, res.Model, defModel)
		for _, model := range list.data {
			if model.Hidden {
				continue
			}
			if model.Availability != nil && conf.Config.TUI.ModelAvailabilityNux[model.ID] == 0 {
				if d.m.noteStartupNotice("codex:nux:" + model.ID + ":" + model.Availability.Message) {
					d.s.cliNotice("tip", model.Availability.Message, "")
				}
			}
			if model.ID == activeModel && model.Upgrade != nil {
				if d.m.noteStartupNotice("codex:upgrade:" + model.ID + ":" + model.Upgrade.UpgradeCopy) {
					d.s.cliNotice("offer", model.Upgrade.UpgradeCopy, model.Upgrade.ModelLink)
				}
			}
		}
	}
	d.s.update(func(i *Info) {
		i.NativeID = res.Thread.ID
		i.Models, i.Modes, i.Images = opts, codexModes, true
		i.Commands = codexCommands
		if i.Mode == "" {
			i.Mode = mode
		}
		i.Model = firstNonEmpty(i.Model, res.Model, defModel)
		i.Effort = firstNonEmpty(i.Effort, res.Effort, defEffort)
		if res.Thread.Name != "" && (i.Title == "" || i.Title == "New chat") {
			i.Title = res.Thread.Name
		}
	})
	return nil
}

// codexStandInEffort is the effort for a stand-in model: the configured one when the model
// offers it, else the default model's default, else the agent's own choice ("").
func codexStandInEffort(opts []Option, pick, configured, defModel, defEffort string) string {
	for _, o := range opts {
		if o.ID == pick && configured != "" && slices.Contains(o.Efforts, configured) {
			return configured
		}
	}
	if pick == defModel {
		return defEffort
	}
	return ""
}

// codexCompactPoint is where Codex compacts a thread by itself. Codex reports 95% of the model's
// window as modelContextWindow and compacts at 90% of the whole window, or earlier at the
// login's model_auto_compact_token_limit (a 600k window with a 575k limit compacted past 540k).
func codexCompactPoint(window, limit int64) int64 {
	if window <= 0 {
		return 0
	}
	at := window * 100 / 95 * 9 / 10
	if limit > 0 && limit < at {
		return limit
	}
	return at
}

func firstOptionID(opts []Option) string {
	if len(opts) > 0 {
		return opts[0].ID
	}
	return ""
}

func (d *codexDriver) exitError(err error) error {
	select {
	case <-d.closed:
	case <-time.After(300 * time.Millisecond):
	}
	if tail := strings.TrimSpace(d.stderr.String()); tail != "" && (d.rpc == nil || isClosed(d.closed)) {
		return fmt.Errorf("Codex stopped: %s", lastLines(tail, 6))
	}
	if re, ok := err.(*rpcError); ok {
		return errors.New("Codex: " + re.Message)
	}
	return err
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (d *codexDriver) prompt(ctx context.Context, text string) error {
	info := d.s.Info()
	mode := firstNonEmpty(info.Mode, "auto")
	approval, _, sandbox := codexPolicy(mode)
	params := map[string]any{"threadId": d.thread(), "input": d.input(text),
		"approvalPolicy": approval, "sandboxPolicy": sandbox}
	if info.Model != "" {
		params["model"] = info.Model
	}
	if info.Effort != "" {
		params["effort"] = info.Effort
	}
	var res struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	d.s.updateQuiet(func(i *Info) {
		i.ActiveMode = mode
		i.chosenModel()
	})
	if err := d.rpc.Call(ctx, "turn/start", params, &res); err != nil {
		d.s.updateQuiet(func(i *Info) { i.ActiveMode = "" })
		return d.exitError(err)
	}
	d.mu.Lock()
	d.turnID, d.live = res.Turn.ID, true
	d.mu.Unlock()
	return nil
}

// steer adds a message to the running turn (turn/steer).
func (d *codexDriver) steer(ctx context.Context, text string) error {
	d.mu.Lock()
	turn := d.turnID
	d.mu.Unlock()
	if turn == "" {
		return errors.New("no running turn")
	}
	return d.rpc.Call(ctx, "turn/steer", map[string]any{"threadId": d.thread(), "expectedTurnId": turn,
		"input": d.input(text)}, nil)
}

// input is a message for Codex: the text, then attached images when the model sees them.
func (d *codexDriver) input(text string) []map[string]any {
	in := []map[string]any{{"type": "text", "text": text}}
	if modelTakesImages(d.s.Info()) {
		for _, a := range d.s.attachedImages(text) {
			in = append(in, map[string]any{"type": "localImage", "path": a.Path})
		}
	}
	return in
}

// codexCommands are the slash commands Covey runs through the app-server.
var codexCommands = []Command{
	{Name: "compact", Description: "Summarize the conversation to free context"},
	{Name: "review", Description: "Review uncommitted changes, or the changes against a branch", Hint: "[base branch]"},
}

// command runs /compact and /review; other commands go to Codex as text.
func (d *codexDriver) command(ctx context.Context, name, args string) (bool, error) {
	switch name {
	case "compact":
		if err := d.rpc.Call(ctx, "thread/compact/start", map[string]any{"threadId": d.thread()}, nil); err != nil {
			return true, err
		}
		d.s.setStatus(StatusWorking, "Compacting")
		return true, nil
	case "review":
		target := map[string]any{"type": "uncommittedChanges"}
		if args != "" {
			target = map[string]any{"type": "baseBranch", "branch": args}
		}
		if err := d.rpc.Call(ctx, "review/start", map[string]any{"threadId": d.thread(), "target": target, "delivery": "inline"}, nil); err != nil {
			return true, err
		}
		d.s.setStatus(StatusWorking, "Reviewing")
		return true, nil
	}
	return false, nil
}

func (d *codexDriver) thread() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.threadID
}

func (d *codexDriver) interrupt(ctx context.Context) error {
	d.mu.Lock()
	turn := d.turnID
	d.mu.Unlock()
	if turn == "" {
		return nil
	}
	return d.rpc.Call(ctx, "turn/interrupt", map[string]string{"threadId": d.thread(), "turnId": turn}, nil)
}

func (d *codexDriver) configure(ctx context.Context, key, value string) error {
	// Codex takes model, effort and policy with each turn.
	switch key {
	case "model", "effort", "mode":
		return nil
	}
	return fmt.Errorf("%w: %s", ErrBadRequest, key)
}

func (d *codexDriver) answer(ctx context.Context, a Answer) error {
	d.mu.Lock()
	p, ok := d.pending[a.Request]
	delete(d.pending, a.Request)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: request is gone", ErrBadRequest)
	}
	switch p.method {
	case "item/tool/requestUserInput":
		answers := map[string]any{}
		for id, v := range a.Answers {
			answers[id] = map[string]any{"answers": v}
		}
		d.rpc.reply(p.id, map[string]any{"answers": answers}, nil)
	case "mcpServer/elicitation/request":
		if a.Choice == "accept" {
			d.rpc.reply(p.id, map[string]any{"action": "accept", "content": p.confirmation}, nil)
		} else {
			d.rpc.reply(p.id, map[string]any{"action": "decline"}, nil)
		}
	case "item/permissions/requestApproval":
		if a.Choice == "accept" || a.Choice == "acceptForSession" {
			// Grant what was asked for.
			it, _ := d.s.item(a.Request)
			var perms json.RawMessage
			if it.Request != nil {
				perms = json.RawMessage(it.Request.Detail)
			}
			scope := "turn"
			if a.Choice == "acceptForSession" {
				scope = "session"
			}
			if !json.Valid(perms) {
				perms = json.RawMessage(`{}`)
			}
			d.rpc.reply(p.id, map[string]any{"permissions": perms, "scope": scope}, nil)
		} else {
			d.rpc.reply(p.id, map[string]any{"permissions": map[string]any{}}, nil)
		}
	default:
		decision := a.Choice
		if decision == "" {
			decision = "cancel"
		}
		d.rpc.reply(p.id, map[string]any{"decision": decision}, nil)
	}
	return nil
}

func (d *codexDriver) stop() {
	if d.stdin != nil {
		_ = d.stdin.Close()
	}
	if d.cmd == nil || d.cmd.Process == nil {
		return
	}
	stopProcess(d.cmd, d.closed)
}

func (d *codexDriver) done() <-chan struct{} { return d.closed }

var codexChoices = []Choice{
	{ID: "accept", Label: "Allow once", Kind: "allow"},
	{ID: "acceptForSession", Label: "Allow for this chat", Kind: "allow_always"},
	{ID: "decline", Label: "Deny", Kind: "deny"},
}

func (d *codexDriver) onRequest(id json.RawMessage, method string, params json.RawMessage) {
	var p struct {
		ItemID      string          `json:"itemId"`
		Command     string          `json:"command"`
		Cwd         string          `json:"cwd"`
		Reason      string          `json:"reason"`
		GrantRoot   string          `json:"grantRoot"`
		Permissions json.RawMessage `json:"permissions"`
		Questions   []struct {
			ID       string    `json:"id"`
			Header   string    `json:"header"`
			Question string    `json:"question"`
			IsOther  bool      `json:"isOther"`
			Options  []QOption `json:"options"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(params, &p)
	itemID := "r-" + newID()
	var r *Request
	var confirmation map[string]bool
	switch method {
	case "item/commandExecution/requestApproval":
		r = &Request{Kind: "permission", Title: "Run this command?", Detail: firstNonEmpty(p.Command, p.Reason), Choices: codexChoices}
		if p.Reason != "" && p.Command != "" {
			r.Detail = p.Command + "\n" + p.Reason
		}
		r.tool, r.input = "exec", mustJSON(map[string]any{"command": p.Command})
	case "item/fileChange/requestApproval":
		r = &Request{Kind: "permission", Title: "Apply these changes?", Detail: firstNonEmpty(p.Reason, p.GrantRoot), Choices: codexChoices}
		if it, ok := d.s.item("t-" + p.ItemID); ok && it.Tool != nil {
			r.Diffs = it.Tool.Diffs
		}
	case "item/permissions/requestApproval":
		r = &Request{Kind: "permission", Title: "Grant more access?", Detail: string(p.Permissions), Choices: codexChoices}
		if p.Reason != "" {
			r.Title = p.Reason
		}
	case "item/tool/requestUserInput":
		r = &Request{Kind: "question", Title: "Codex has a question"}
		for _, q := range p.Questions {
			r.Questions = append(r.Questions, Question{ID: q.ID, Header: q.Header, Question: q.Question, Options: q.Options, Other: q.IsOther || len(q.Options) == 0})
		}
		if len(r.Questions) == 1 {
			r.Title = r.Questions[0].Question
		}
	case "mcpServer/elicitation/request":
		r, confirmation = codexToolConfirmation(params)
		if r == nil {
			d.rpc.reply(id, map[string]any{"action": "decline"}, nil)
			d.s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice,
				Text: "An MCP tool requested a form or sign-in link that needs a client with form support."})
			return
		}
	default:
		d.rpc.reply(id, nil, &rpcError{Code: rpcMethodNotFound, Message: "Covey does not provide " + method})
		return
	}
	d.mu.Lock()
	d.pending[itemID] = codexPending{id: id, method: method, confirmation: confirmation}
	d.mu.Unlock()
	d.m.openRequest(d.s, Item{ID: itemID, Request: r})
}

// codexToolConfirmation supports consent prompts with an empty object or one
// boolean field. Form contents must reflect an explicit answer by the owner.
func codexToolConfirmation(params json.RawMessage) (*Request, map[string]bool) {
	var p struct {
		Server  string `json:"serverName"`
		Mode    string `json:"mode"`
		Message string `json:"message"`
		Schema  struct {
			Type       string   `json:"type"`
			Required   []string `json:"required"`
			Properties map[string]struct {
				Type        string `json:"type"`
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"properties"`
		} `json:"requestedSchema"`
	}
	if json.Unmarshal(params, &p) != nil || p.Message == "" || p.Schema.Type != "object" ||
		(p.Mode != "" && p.Mode != "form" && p.Mode != "openai/form" && p.Mode != "openaiForm") ||
		len(p.Schema.Properties) > 1 {
		return nil, nil
	}
	if len(p.Schema.Required) > len(p.Schema.Properties) {
		return nil, nil
	}
	content := map[string]bool{}
	message := p.Message
	for field, option := range p.Schema.Properties {
		if option.Type != "boolean" || len(p.Schema.Required) == 1 && p.Schema.Required[0] != field {
			return nil, nil
		}
		content[field] = true
		message += "\n" + firstNonEmpty(option.Description, option.Title, field)
	}
	return &Request{
		Kind: RequestPermission, Title: clipN(firstNonEmpty(p.Server, "MCP tool")+" asks for approval", 120),
		Detail: clipN(message, 3000), requireOwner: true,
		Choices: []Choice{{ID: "accept", Label: "Allow once", Kind: "allow"}, {ID: "decline", Label: "Deny", Kind: "deny"}},
	}, content
}

func (d *codexDriver) onNotify(method string, params json.RawMessage) {
	var p struct {
		Item       json.RawMessage                 `json:"item"`
		ItemID     string                          `json:"itemId"`
		Delta      string                          `json:"delta"`
		Name       string                          `json:"name"`
		Plan       []struct{ Step, Status string } `json:"plan"`
		RateLimits json.RawMessage                 `json:"rateLimits"`
		Message    string                          `json:"message"`   // warning, guardianWarning
		Summary    string                          `json:"summary"`   // configWarning, deprecationNotice
		Details    *string                         `json:"details"`   // configWarning, deprecationNotice
		FromModel  string                          `json:"fromModel"` // model/rerouted
		ToModel    string                          `json:"toModel"`
		WillRetry  bool                            `json:"willRetry"`
		Error      struct {
			Message string `json:"message"`
		} `json:"error"`
		Turn struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
		TokenUsage struct {
			Total struct {
				Input      int64 `json:"inputTokens"` // cached included
				Cached     int64 `json:"cachedInputTokens"`
				CacheWrite int64 `json:"cacheWriteInputTokens"`
				Output     int64 `json:"outputTokens"`
				Reasoning  int64 `json:"reasoningOutputTokens"`
				Total      int64 `json:"totalTokens"`
			} `json:"total"`
			Last struct {
				Total int64 `json:"totalTokens"`
			} `json:"last"`
			Window int64 `json:"modelContextWindow"`
		} `json:"tokenUsage"`
	}
	if d.s.cliEvent(method, params) {
		return
	}
	d.m.noteType(d.p.ID, "codex", method)
	if json.Unmarshal(params, &p) != nil {
		return
	}
	switch method {
	case "turn/started":
		d.mu.Lock()
		d.turnID, d.live = p.Turn.ID, true
		d.mu.Unlock()
	case "item/started", "item/completed":
		d.item(p.Item, method == "item/completed", false)
	case "item/agentMessage/delta":
		d.s.appendText("t-"+p.ItemID, KindText, p.Delta)
		d.s.setStatusIfWorking("Writing")
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		d.s.appendText("t-"+p.ItemID, KindThought, p.Delta)
		d.s.setStatusIfWorking("Thinking")
	case "item/reasoning/summaryPartAdded":
		d.s.appendText("t-"+p.ItemID, KindThought, "\n\n")
	case "item/commandExecution/outputDelta":
		d.s.modify("t-"+p.ItemID, func(it *Item) {
			if it.Tool != nil {
				it.Tool.Output += p.Delta
				if len(it.Tool.Output) > maxOutput {
					it.Tool.Output = "…" + it.Tool.Output[len(it.Tool.Output)-maxOutput:]
				}
			}
		})
	case "turn/plan/updated":
		steps := make([]PlanStep, 0, len(p.Plan))
		for _, s := range p.Plan {
			status := map[string]string{"inProgress": "in_progress", "completed": "completed"}[s.Status]
			if status == "" {
				status = "pending"
			}
			steps = append(steps, PlanStep{Text: s.Step, Status: status})
		}
		d.s.upsert(Item{ID: "plan-" + d.s.info.ID, Kind: KindPlan, Plan: steps})
	case "thread/name/updated":
		if p.Name != "" {
			d.s.update(func(i *Info) { i.Title = p.Name })
		}
	case "thread/tokenUsage/updated":
		d.mu.Lock()
		limit := d.compactLimit
		d.mu.Unlock()
		d.s.update(func(i *Info) {
			if i.Usage == nil {
				i.Usage = &Usage{}
			}
			t := p.TokenUsage.Total
			i.Usage.InputTokens, i.Usage.OutputTokens = t.Input, t.Output
			i.Usage.CacheReadTokens, i.Usage.CacheWriteTokens = t.Cached, t.CacheWrite
			i.Usage.ReasoningTokens = t.Reasoning
			i.Usage.ContextUsed, i.Usage.ContextSize = p.TokenUsage.Last.Total, p.TokenUsage.Window
			i.Usage.ContextCompactAt = codexCompactPoint(p.TokenUsage.Window, limit)
		})
	case "account/rateLimits/updated":
		if limits := codexLimits(p.RateLimits); len(limits) > 0 {
			d.s.update(func(i *Info) { i.Limits = limits })
			d.m.noteLimits(d.p, d.s.Info().Account, limits)
		}
	case "guardianWarning":
		if p.Message != "" {
			d.s.cliNotice("warning", p.Message, "")
		}
	case "configWarning", "deprecationNotice":
		if d.ownConfigWarning(p.Summary) {
			break
		}
		if text := strings.TrimSpace(p.Summary); text != "" {
			if p.Details != nil && strings.TrimSpace(*p.Details) != "" {
				text += ": " + strings.TrimSpace(*p.Details)
			}
			d.s.cliNotice("warning", text, "")
		}
	case "model/rerouted":
		if p.ToModel != "" {
			d.s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Codex moved this turn from " + p.FromModel + " to " + p.ToModel})
			// Only this turn: the next one asks for the chosen model again.
			d.s.update(func(i *Info) {
				i.switchModel(p.FromModel, p.ToModel, "A safety check moved this turn. The chosen model is tried again with your next message.", true)
			})
		}
	case "error":
		if p.WillRetry {
			d.s.setStatusIfWorking("Codex is retrying")
		} else if p.Error.Message != "" {
			d.s.upsert(Item{ID: "err-" + newID(), Kind: KindError, Text: p.Error.Message})
		}
	case "turn/completed":
		d.mu.Lock()
		d.live, d.turnID = false, ""
		d.mu.Unlock()
		msg := ""
		if p.Turn.Status == "failed" && p.Turn.Error != nil {
			msg = p.Turn.Error.Message
		}
		d.m.turnDone(d.s, msg)
	}
}

// item maps a Codex thread item onto the chat. history is true for items read back on resume.
func (d *codexDriver) item(raw json.RawMessage, completed, history bool) {
	var it struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Text    string `json:"text"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Summary  []string `json:"summary"`
		Reason   []string `json:"-"`
		Command  string   `json:"command"`
		Output   string   `json:"aggregatedOutput"`
		Status   string   `json:"status"`
		ExitCode *int     `json:"exitCode"`
		Changes  []struct {
			Path string `json:"path"`
			Diff string `json:"diff"`
		} `json:"changes"`
		Server string          `json:"server"`
		Tool   string          `json:"tool"`
		Args   json.RawMessage `json:"arguments"`
		Result json.RawMessage `json:"result"`
		Query  string          `json:"query"`
		// collabAgentToolCall: a subagent Codex started or talked to.
		Prompt    *string                    `json:"prompt"`
		Model     *string                    `json:"model"`
		Receivers []string                   `json:"receiverThreadIds"`
		States    map[string]codexAgentState `json:"agentsStates"`
	}
	if json.Unmarshal(raw, &it) != nil || it.ID == "" {
		return
	}
	d.m.noteType(d.p.ID, "codex/item", it.Type)
	id := "t-" + it.ID
	status := map[string]string{"inProgress": "running", "completed": "done", "failed": "failed", "declined": "declined"}[it.Status]
	switch it.Type {
	case "userMessage":
		if !history {
			return // Covey shows the prompt itself
		}
		var b strings.Builder
		for _, c := range it.Content {
			if c.Type == "text" {
				b.WriteString(c.Text)
			}
		}
		d.s.upsert(Item{ID: id, Kind: KindUser, Text: b.String()})
	case "agentMessage", "plan":
		if completed || history {
			d.s.upsert(Item{ID: id, Kind: KindText, Text: it.Text})
		}
	case "reasoning":
		if completed || history {
			text := strings.Join(it.Summary, "\n\n")
			if strings.TrimSpace(text) == "" {
				if cur, ok := d.s.item(id); ok {
					text = cur.Text
				}
			}
			if strings.TrimSpace(text) != "" {
				d.s.upsert(Item{ID: id, Kind: KindThought, Text: text})
			}
		}
	case "commandExecution":
		t := Tool{Name: "shell", Kind: "exec", Title: "Run a command", Input: it.Command, Status: status}
		if cur, ok := d.s.item(id); ok && cur.Tool != nil && it.Output == "" {
			t.Output = cur.Tool.Output
		} else {
			t.Output = clip(it.Output)
		}
		if it.ExitCode != nil && *it.ExitCode != 0 && t.Status == "done" {
			t.Status = "failed"
		}
		d.s.upsert(Item{ID: id, Kind: KindTool, Tool: &t})
		if !history && status == "running" {
			d.s.setStatusIfWorking(clipN(it.Command, 80))
		}
	case "fileChange":
		t := Tool{Name: "apply_patch", Kind: "edit", Status: status}
		var paths []string
		for _, c := range it.Changes {
			paths = append(paths, baseName(c.Path))
			df := Diff{Path: c.Path, Patch: clip(c.Diff)}
			for _, line := range strings.Split(c.Diff, "\n") {
				switch {
				case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
				case strings.HasPrefix(line, "+"):
					df.Added++
				case strings.HasPrefix(line, "-"):
					df.Gone++
				}
			}
			t.Diffs = append(t.Diffs, df)
		}
		t.Title = "Edit " + strings.Join(paths, ", ")
		d.s.upsert(Item{ID: id, Kind: KindTool, Tool: &t})
	case "mcpToolCall":
		t := Tool{Name: it.Server + "." + it.Tool, Kind: "other", Title: it.Tool, Input: clipN(string(it.Args), 600), Status: status}
		if len(it.Result) > 0 && string(it.Result) != "null" {
			t.Output = clip(string(it.Result))
		}
		d.s.upsert(Item{ID: id, Kind: KindTool, Tool: &t})
	case "webSearch":
		t := Tool{Name: "web_search", Kind: "fetch", Title: "Search the web: " + it.Query, Input: it.Query, Status: firstNonEmpty(status, "done")}
		d.s.upsert(Item{ID: id, Kind: KindTool, Tool: &t})
	case "collabAgentToolCall":
		t := Tool{Name: it.Tool, Kind: "agent", Status: status}
		prompt := ""
		if it.Prompt != nil {
			prompt = *it.Prompt
		}
		switch it.Tool {
		case "spawnAgent":
			t.Title = "Agent: " + firstNonEmpty(clipN(firstLine(prompt), 80), "subagent")
		case "wait":
			t.Title = "Wait for agents"
		case "sendInput":
			t.Title = "Message an agent"
		case "closeAgent":
			t.Title = "Close an agent"
		default:
			t.Title = "Agents: " + it.Tool
		}
		t.Input = clip(prompt)
		ag := &SubAgent{Status: status}
		if it.Model != nil {
			ag.Type = *it.Model
		}
		var notes []string
		for _, rid := range it.Receivers {
			st, ok := it.States[rid]
			if !ok {
				continue
			}
			ag.Status = map[string]string{"pendingInit": "running", "running": "running", "completed": "done",
				"errored": "failed", "shutdown": "done", "notFound": "failed"}[st.Status]
			if st.Message != nil && *st.Message != "" {
				notes = append(notes, *st.Message)
			}
		}
		ag.Summary = clipN(strings.Join(notes, "\n\n"), 2000)
		d.s.upsert(Item{ID: id, Kind: KindTool, Tool: &t, Agent: ag})
	case "contextCompaction":
		d.s.upsert(Item{ID: id, Kind: KindNotice, Text: "Conversation compacted"})
		d.s.forgetRequestsTold()
	}
}

type codexAgentState struct {
	Status  string  `json:"status"`
	Message *string `json:"message"`
}

// codexLimits reads a Codex rate-limit snapshot.
func codexLimits(raw json.RawMessage) []Limit {
	var rl struct {
		Primary, Secondary *struct {
			Used     float64 `json:"usedPercent"`
			Minutes  int64   `json:"windowDurationMins"`
			ResetsAt int64   `json:"resetsAt"`
		}
	}
	if json.Unmarshal(raw, &rl) != nil {
		return nil
	}
	var out []Limit
	for _, w := range []*struct {
		Used     float64 `json:"usedPercent"`
		Minutes  int64   `json:"windowDurationMins"`
		ResetsAt int64   `json:"resetsAt"`
	}{rl.Primary, rl.Secondary} {
		if w == nil {
			continue
		}
		l := Limit{Window: windowName(w.Minutes), UsedPercent: w.Used, ResetsAt: w.ResetsAt}
		if l.ResetsAt > 1e12 {
			l.ResetsAt /= 1000
		}
		if l.UsedPercent < 1 && w.Minutes > 0 && l.ResetsAt-time.Now().Unix() >= w.Minutes*60-rollingSlack {
			l.ResetsAt = 0 // a rolling "now + the window": nobody has started it
		}
		out = append(out, l)
	}
	return out
}

func windowName(minutes int64) string {
	switch {
	case minutes <= 0:
		return "limit"
	case minutes == 300:
		return "5h"
	case minutes == 1440:
		return "day"
	case minutes == 10080:
		return "week"
	case minutes >= 40000 && minutes <= 45000:
		return "month"
	case minutes%1440 == 0:
		return fmt.Sprintf("%dd", minutes/1440)
	case minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dm", minutes)
}
