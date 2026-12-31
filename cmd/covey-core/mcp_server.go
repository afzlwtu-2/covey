//go:build !slim || agents || mcp

// `covey mcp`: an MCP server (stdio, JSON-RPC 2.0) that gives coding agents Covey's tools — their chat and its operating device, the interaction mode, paired devices, the operator's browser, ports, files, commands, Developer Mode, notifications and questions to the owner, and the Agent Hub. See docs/COVEY_MCP.md.
package main

import (
	"bufio"
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/selfexe"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
	"covey/internal/auth"
	"covey/internal/browserhost"
	"covey/internal/mcpgate"
	"covey/internal/netgw"
	"covey/internal/storage"
	"covey/protocol"
)

// mcpProtocols are the MCP versions this server speaks, newest first.
var mcpProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// mcpInstructions stays short: every session pays for it, and Claude Code cuts it at 2 KB. How a
// tool works belongs in the tool.
const mcpInstructions = `Covey connects this device with the owner's other devices and keeps their rules, memories and requests.
- session_start once, first (folder, task), and again after a compaction. It claims the project lock; release it with project_lock when done and take over only a stale one.
- requests: add each thing the owner asks for, also while you work, and keep its status current. Plain questions: answer in chat when idle; action=answer only while busy with other work.
- ask_user for decisions that are the owner's (ask_result while it is pending); notify_user for news.
- credential_run uses a named credential without showing it; credential_check before a long job.
- browser, run_command, devices_list and covey_cli reach the owner's devices. hub_read opens guides named in the rules.
- mcp: everything else. Other MCP servers are not loaded; use them when a task needs one: action=tools server=NAME, then action=call.`

// mcpDeviceInstructions are for a device without the Agents add-on.
const mcpDeviceInstructions = `Covey connects this device with the owner's other devices.
- devices_list, run_command, browser and covey_cli reach them; notify_user alerts the owner.
- session_start gives the project's lock, notes and memories, once at the start.
- mcp: everything else. Other MCP servers are not loaded; use them when a task needs one: action=tools server=NAME, then action=call.`

type mcpEnv struct {
	state string
	store *storage.Store
	id    *auth.Identity
	exe   string
	chat  string // COVEY_CHAT_ID, empty outside a Covey chat
	// client is the MCP client's name from initialize ("claude-code", "codex-mcp-client"…).
	client string
	route  func() (string, string)
	// folder is where an agent connected by key works; it has no process here to tell.
	folder string
	byKey  bool
	// notify sends the client a notification (nil when it cannot hear any).
	notify func(method string)

	gateMu   sync.Mutex
	gate     *mcpgate.Gate // the owner's other MCP servers (mcp_gate.go)
	learning map[string]bool

	browsers *mcpBrowsers
	ports    *mcpPorts

	// Outside a Covey chat: the agent CLI above this server and its CLI session (cli_session.go).
	cliMu   sync.Mutex
	cliProc *cliProc
	cliCur  agentchat.CLISession

	// rulesKnown: the client's own rules file brings in the owner's shared rules.
	rulesKnown bool

	// Projects whose lock this MCP process explicitly released, so auto-recheck does not reclaim them.
	lockMu        sync.Mutex
	releasedLocks map[string]bool
}

func (e *mcpEnv) markLockReleased(project string, released bool) {
	if project == "" {
		return
	}
	e.lockMu.Lock()
	defer e.lockMu.Unlock()
	if released {
		if e.releasedLocks == nil {
			e.releasedLocks = map[string]bool{}
		}
		e.releasedLocks[project] = true
	} else if e.releasedLocks != nil {
		delete(e.releasedLocks, project)
	}
}

func (e *mcpEnv) wasLockReleased(project string) bool {
	if project == "" {
		return false
	}
	e.lockMu.Lock()
	defer e.lockMu.Unlock()
	return e.releasedLocks[project]
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"inputSchema"`
	run         func(ctx context.Context, e *mcpEnv, args map[string]any) (any, error)
	hidden      bool // callable but not listed (renamed tools kept for a release)
	// full is the whole input schema when Schema lists only the usual arguments; the `mcp` tool
	// shows it (action=tools server=covey tool=NAME).
	full map[string]any
}

// mcpImage is a tool result that is a picture.
type mcpImage struct {
	PNG  []byte
	Note string
}

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// mcpSession answers one client's messages.
type mcpSession struct {
	e      *mcpEnv
	ctx    context.Context
	write  func(any)
	tools  []mcpTool
	calls  map[string]context.CancelFunc
	callMu sync.Mutex
	wg     sync.WaitGroup
}

func newMCPSession(ctx context.Context, e *mcpEnv, write func(any)) *mcpSession {
	return &mcpSession{e: e, ctx: ctx, write: write, tools: mcpTools(), calls: map[string]context.CancelFunc{}}
}

func (s *mcpSession) result(id json.RawMessage, v any) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": v})
}

func (s *mcpSession) fail(id json.RawMessage, code int, msg string) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

// listed are the tools a client sees: Covey's main ones and those of the project's servers.
func (s *mcpSession) listed() []mcpTool {
	var out []mcpTool
	agents := s.e.store == nil || s.e.store.ModuleEnabled("agents")
	for _, t := range s.tools {
		if needsAgents[t.Name] && !agents {
			continue
		}
		if coreTools[t.Name] || t.Name == "agent_rules" && !s.e.rulesKnown {
			out = append(out, t)
		}
	}
	return append(out, s.e.directTools()...)
}

func (s *mcpSession) find(name string) *mcpTool {
	for i := range s.tools {
		if s.tools[i].Name == name {
			return &s.tools[i]
		}
	}
	if strings.Contains(name, "__") {
		for _, t := range s.e.directTools() {
			if t.Name == name {
				return &t
			}
		}
	}
	return nil
}

func mcpCommand(e *mcpEnv, in io.Reader, out io.Writer) error {
	var wmu sync.Mutex
	write := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer e.close()
	s := newMCPSession(ctx, e, write)
	e.notify = func(method string) { write(map[string]any{"jsonrpc": "2.0", "method": method}) }
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if err := json.Unmarshal(line, &m); err != nil {
			s.fail(json.RawMessage("null"), -32700, "parse error")
			continue
		}
		s.handle(m)
	}
	cancel()
	s.wg.Wait()
	return sc.Err()
}

// followProjects tells the client when the project's servers were changed in Covey or by another chat.
func (s *mcpSession) followProjects() {
	g := s.e.useGate()
	dir := filepath.Dir(mcpgate.ProjectsFile(mcpgate.Hub(g.Home)))
	if _, err := os.Stat(dir); err != nil {
		return
	}
	last := mcpgate.ProjectServers(mcpgate.Hub(g.Home), g.Project)
	for range watchDir(s.ctx, dir) {
		if now := mcpgate.ProjectServers(mcpgate.Hub(g.Home), g.Project); !slices.Equal(now, last) {
			last = now
			s.e.toolsChanged()
		}
	}
}

func (s *mcpSession) handle(m rpcMsg) {
	e := s.e
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
			ClientInfo      struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		}
		_ = json.Unmarshal(m.Params, &p)
		e.client = p.ClientInfo.Name
		version := mcpProtocols[0]
		for _, v := range mcpProtocols {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		s.result(m.ID, map[string]any{"protocolVersion": version,
			"capabilities": map[string]any{"tools": map[string]any{"listChanged": e.notify != nil}, "resources": map[string]any{"listChanged": false}},
			"serverInfo":   map[string]any{"name": "covey", "title": "Covey", "version": protocol.AppVersion},
			"instructions": e.instructionsFor(p.ClientInfo.Name)})
		if e.notify != nil {
			go s.followProjects()
		}
	case "resources/list":
		rctx, rcancel := context.WithTimeout(s.ctx, 10*time.Second)
		s.result(m.ID, map[string]any{"resources": e.resources(rctx)})
		rcancel()
	case "resources/templates/list":
		s.result(m.ID, map[string]any{"resourceTemplates": []any{}})
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(m.Params, &p)
		rctx, rcancel := context.WithTimeout(s.ctx, 10*time.Second)
		res, err := e.readResource(rctx, p.URI)
		rcancel()
		if err != nil {
			s.fail(m.ID, -32002, err.Error())
		} else {
			s.result(m.ID, res)
		}
	case "notifications/initialized", "notifications/roots/list_changed":
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			s.callMu.Lock()
			if c := s.calls[string(p.RequestID)]; c != nil {
				c()
			}
			s.callMu.Unlock()
		}
	case "ping":
		s.result(m.ID, map[string]any{})
	case "tools/list":
		s.result(m.ID, map[string]any{"tools": s.listed()})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			s.fail(m.ID, -32602, "invalid params")
			return
		}
		t := s.find(p.Name)
		if t == nil {
			s.fail(m.ID, -32602, "unknown tool "+p.Name)
			return
		}
		if p.Arguments == nil {
			p.Arguments = map[string]any{}
		}
		cctx, ccancel := context.WithCancel(s.ctx)
		key := string(m.ID)
		s.callMu.Lock()
		s.calls[key] = ccancel
		s.callMu.Unlock()
		s.wg.Go(func() {
			defer func() {
				s.callMu.Lock()
				delete(s.calls, key)
				s.callMu.Unlock()
				ccancel()
			}()
			v, err := t.run(cctx, e, p.Arguments)
			s.result(m.ID, toolResult(v, err))
		})
	default:
		if len(m.ID) > 0 {
			s.fail(m.ID, -32601, "method not found: "+m.Method)
		}
	}
}

func toolResult(v any, err error) any {
	if err != nil {
		return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
	}
	switch x := v.(type) {
	case rawResult:
		return json.RawMessage(x)
	case mcpImage:
		content := []any{map[string]any{"type": "image", "mimeType": "image/png", "data": x.PNG}}
		if x.Note != "" {
			content = append(content, map[string]any{"type": "text", "text": x.Note})
		}
		return map[string]any{"content": content}
	case string:
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": x}}}
	case json.RawMessage:
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(x)}}}
	}
	// Compact and without \u003c escapes: agents pay for every character.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.TrimSpace(b.String())}}}
}

func (e *mcpEnv) close() {
	e.gateMu.Lock()
	gate := e.gate
	e.gateMu.Unlock()
	if gate != nil {
		defer gate.Close()
	}
	if e.browsers != nil {
		// Refreshed Firefox cookies go back before the sessions end.
		e.browsers.mu.Lock()
		var firefox []*mcpBrowser
		for _, b := range e.browsers.open {
			if b.opts.Accounts && b.opts.Browser == "firefox" {
				firefox = append(firefox, b)
			}
		}
		e.browsers.mu.Unlock()
		for _, b := range firefox {
			_ = e.syncFirefox(context.Background(), b.device, b)
		}
		e.browsers.closeAll()
	}
	if e.ports != nil {
		e.ports.closeAll()
	}
}

// --- helpers the tools share ---

// chatAPI calls the running agent's chat API over its 0600 socket.
func (e *mcpEnv) chatAPI(ctx context.Context, method, path string, in, out any) error {
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d gwsocket.Dialer
		return d.DialContext(ctx, "unix", chatSocket(e.state))
	}}}
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://covey"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := hc.Do(req)
	if err != nil {
		if e.store != nil && !e.store.ModuleEnabled("agents") {
			return errors.New("this needs Covey's Agents add-on on this device; the owner can turn it on in Settings → Add-ons")
		}
		return fmt.Errorf("the Covey agent is not running on this device (%w)", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if res.StatusCode >= 300 {
		if out != nil {
			_ = json.Unmarshal(raw, out)
		}
		var pe struct{ Code, Message string }
		_ = json.Unmarshal(raw, &pe)
		return errors.New(firstNonEmptyString(pe.Message, pe.Code, res.Status))
	}
	if out == nil {
		return nil
	}
	if p, ok := out.(*json.RawMessage); ok {
		*p = raw
		return nil
	}
	return json.Unmarshal(raw, out)
}

// cli runs a covey-core subcommand with this state and returns its standard output.
func (e *mcpEnv) cli(ctx context.Context, stdin []byte, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, e.exe, append([]string{"--state", e.state}, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		// The CLI prints {"code":…,"message":…} on failure; show the message.
		var pe struct{ Code, Message string }
		for _, l := range strings.Split(msg, "\n") {
			if json.Unmarshal([]byte(l), &pe) == nil && pe.Message != "" {
				msg = pe.Message
			}
		}
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 4000 {
			msg = msg[len(msg)-4000:]
		}
		return stdout.Bytes(), fmt.Errorf("covey %s: %s", args[0], firstNonEmptyString(msg, err.Error()))
	}
	return stdout.Bytes(), nil
}

// allChats is the chat API's overview with the background chats, which the owner's list leaves out.
const allChats = agentchat.Prefix + "?background=1"

// background says whether this agent works in a background chat, which leaves the project lock
// to the chat that started it, and returns that chat's ID.
func (e *mcpEnv) background(ctx context.Context) string {
	info, _ := e.chatInfo(ctx)
	return info.Parent
}

// chatInfo is this agent's chat as the chat API lists it.
func (e *mcpEnv) chatInfo(ctx context.Context) (agentchat.Info, error) {
	if e.chat == "" {
		return agentchat.Info{}, errors.New("this agent does not run in a Covey chat (COVEY_CHAT_ID is not set); device tools still work")
	}
	var ov struct {
		Sessions []agentchat.Info `json:"sessions"`
	}
	if err := e.chatAPI(ctx, http.MethodGet, allChats, nil, &ov); err != nil {
		return agentchat.Info{}, err
	}
	for _, s := range ov.Sessions {
		if s.ID == e.chat {
			return s, nil
		}
	}
	return agentchat.Info{}, errors.New("Covey does not list this chat (" + e.chat + ")")
}

// operator is the device operating this chat ("" when it is this one or unknown).
func (e *mcpEnv) operator(ctx context.Context) (agentchat.Operator, error) {
	var op agentchat.Operator
	if e.chat == "" {
		return op, errors.New("not in a Covey chat")
	}
	err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/sessions/"+e.chat+"/operator", nil, &op)
	return op, err
}

// grant is the operating device's token for this chat ("" without one).
func (e *mcpEnv) grant(ctx context.Context, peer string) string {
	if e.chat == "" || peer == "" {
		return ""
	}
	var g agentchat.OperatorGrant
	if e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/sessions/"+e.chat+"/operator/grant", nil, &g) != nil || g.Device != peer {
		return ""
	}
	return g.Token
}

// device resolves a device argument: "" or "operator" is the operating device (this one when
// the owner works here or outside a chat), "this"/"local"/"self" this device, else a paired
// device by name, alias or ID prefix. It returns "" for this device.
func (e *mcpEnv) device(ctx context.Context, arg string) (string, error) {
	a := strings.TrimSpace(arg)
	switch strings.ToLower(a) {
	case "this", "local", "self", "here":
		return "", nil
	case "", "operator":
		if e.chat == "" {
			if strings.EqualFold(a, "operator") {
				return "", errors.New("not in a Covey chat, so there is no operating device; name a device")
			}
			return "", nil
		}
		op, err := e.operator(ctx)
		if err != nil {
			return "", err
		}
		if op.Here {
			return "", nil
		}
		return op.Device, nil
	}
	if e.id != nil && (strings.EqualFold(a, e.id.Name) || a == e.id.ID) {
		return "", nil
	}
	if p, ok := matchAgentSSHPeer(e.store, a); ok {
		return p.ID, nil
	}
	peers, err := e.store.Peers()
	if err != nil {
		return "", err
	}
	var hits []storage.Peer
	for _, p := range peers {
		if p.Status != "paired" {
			continue
		}
		if strings.EqualFold(p.Name, a) || strings.EqualFold(p.Alias, a) || strings.EqualFold(protocol.DeviceDisplayName(p.Name), a) ||
			(len(a) >= 6 && strings.HasPrefix(p.ID, strings.ToLower(a))) {
			hits = append(hits, p)
		}
	}
	if len(hits) == 1 {
		return hits[0].ID, nil
	}
	if len(hits) > 1 {
		return "", fmt.Errorf("%q names %d devices; use its ID", a, len(hits))
	}
	return "", fmt.Errorf("no paired device %q (devices_list shows them)", a)
}

func (e *mcpEnv) peerName(id string) string {
	if id == "" {
		if e.id != nil {
			return e.id.Name
		}
		return "this device"
	}
	if p, err := e.store.Peer(id); err == nil {
		if p.Alias != "" {
			return p.Alias
		}
		return protocol.DeviceDisplayName(p.Name)
	}
	return shortID(id)
}

// peerCall sends a JSON request to a paired device's Covey with extra headers.
func (e *mcpEnv) peerCall(ctx context.Context, peer, method, path string, headers map[string]string, in, out any) error {
	ctx = netgw.WithFeature(ctx, netgw.Feature(path))
	dial := newPeerDialer(e.store, e.id, e.state, e.route, "", "")
	hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, peer) }}}
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://covey.peer"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Covey-Version", "1")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach %s: %w", e.peerName(peer), err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode >= 300 {
		var pe protocol.Error
		_ = json.Unmarshal(raw, &pe)
		return fmt.Errorf("%s: %s", e.peerName(peer), firstNonEmptyString(pe.Message, pe.Code, res.Status))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// agentStream dials a paired device's agent over its best route with dial (agent SSH or an
// operate tunnel).
func (e *mcpEnv) agentStream(ctx context.Context, dial agentStreamDialer, peer string) (net.Conn, error) {
	iface, cidr := e.route()
	conn, _, err := dialAgentStream(ctx, dial, e.store, e.id, peer, e.state, iface, cidr, "", "auto", "auto", false, "", "")
	return conn, err
}

// --- argument helpers ---

func argString(a map[string]any, k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%f", v), "0"), ".")
	}
	return ""
}

func argInt(a map[string]any, k string, def int) int {
	switch v := a[k].(type) {
	case int:
		return v
	case float64:
		return int(v)
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func argBool(a map[string]any, k string) bool {
	switch v := a[k].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1" || v == "yes"
	}
	return false
}

func argStrings(a map[string]any, k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	case string:
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

// schema builds a JSON schema for an object with the given properties (name → description,
// with a type prefix like "string:", "integer:", "boolean:", "array:") and required names.
// jsonSchemaTypes are the type prefixes schema accepts ("integer: The count.").
var jsonSchemaTypes = map[string]bool{"string": true, "integer": true, "number": true, "boolean": true, "array": true, "object": true}

func schema(props map[string]string, required ...string) map[string]any {
	p := map[string]any{}
	for name, spec := range props {
		// "type: description"; a description that merely holds a colon is a string's.
		typ, desc, ok := strings.Cut(spec, ":")
		if !ok || !jsonSchemaTypes[typ] {
			typ, desc = "string", spec
		}
		prop := map[string]any{"type": typ, "description": strings.TrimSpace(desc)}
		if typ == "array" {
			prop["items"] = map[string]any{"type": "string"}
		}
		p[name] = prop
	}
	out := map[string]any{"type": "object", "properties": p}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// mcpMain serves MCP on stdin/stdout until the agent closes it.
func mcpMain(s *storage.Store, state string, id *auth.Identity, route func() (string, string)) error {
	exe, err := selfexe.Path()
	if err != nil {
		return err
	}
	peerEndpoint = agentEndpoint(state)
	e := &mcpEnv{state: state, store: s, id: id, exe: exe, chat: chatOfProcess(os.Getpid()), route: route,
		browsers: &mcpBrowsers{open: map[string]*mcpBrowser{}}, ports: &mcpPorts{}}
	return mcpCommand(e, os.Stdin, os.Stdout)
}

const browserUsage = "browser-endpoint [--visible] [--accounts] [--browser chromium|chrome|edge|brave|firefox] [--profile NAME] | browser-profiles | browser-sync | browser-stop"

// browserCommand: `browser-endpoint` prints {"address":"127.0.0.1:N"} of the browser agents
// drive here (starting one on Linux; --accounts with the owner's sign-ins), `browser-profiles`
// lists the signed-in profiles, `browser-sync` writes refreshed Firefox cookies back and
// `browser-stop` quits Covey's browsers.
func browserCommand(state string, a []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	switch a[0] {
	case "browser-stop":
		return browserhost.Stop(state)
	case "browser-profiles":
		return output(browserhost.Profiles())
	case "browser-sync":
		res, err := browserhost.SyncFirefox(ctx, state)
		if err != nil {
			return err
		}
		return output(res)
	}
	var o browserhost.Options
	for i := 1; i < len(a); i++ {
		switch {
		case a[i] == "--visible":
			o.Visible = true
		case a[i] == "--accounts":
			o.Accounts = true
		case a[i] == "--browser" && i+1 < len(a):
			o.Browser, i = a[i+1], i+1
		case a[i] == "--profile" && i+1 < len(a):
			o.Profile, i = a[i+1], i+1
		default:
			return errors.New(browserUsage)
		}
	}
	addr, err := browserhost.EndpointWith(ctx, state, o)
	if err != nil {
		return err
	}
	return output(map[string]string{"address": addr})
}

// modeCommand shows or sets the agents' interaction mode through the running agent.
func modeCommand(state string, a []string) error {
	e := &mcpEnv{state: state}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out map[string]string
	switch {
	case len(a) == 0:
		if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/mode", nil, &out); err != nil {
			return err
		}
	case len(a) == 1 && (a[0] == agentchat.ModeAttended || a[0] == agentchat.ModeUnattended):
		if err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/mode", map[string]string{"mode": a[0]}, &out); err != nil {
			return err
		}
	default:
		return errors.New("mode [attended|unattended]")
	}
	return output(out)
}

// chatOfProcess finds the Covey chat an MCP server serves: COVEY_CHAT_ID, or (agents such as
// Codex start MCP servers with a trimmed environment) the nearest ancestor's.
func chatOfProcess(pid int) string {
	if v := strings.TrimSpace(os.Getenv("COVEY_CHAT_ID")); v != "" {
		return v
	}
	for range 6 {
		ppid := parentPID(pid)
		if ppid <= 1 {
			return ""
		}
		pid = ppid
		if v := environValue(fmt.Sprintf("/proc/%d/environ", pid), "COVEY_CHAT_ID"); v != "" {
			return v
		}
	}
	return ""
}

func parentPID(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	// pid (comm) state ppid …; comm may hold spaces and parentheses.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

func environValue(path, key string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, kv := range strings.Split(string(b), "\x00") {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
