// `covey statusline codex-mcp`: Covey's status line for Codex, served as Codex's experimental status line provider (a stdio MCP server whose statusline resource Codex reads about once a second with the thread's snapshot), showing the same line as Claude Code, Qwen Code and Antigravity.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"covey/internal/agentchat"
	"covey/internal/mcpreg"
	"covey/protocol"
)

const (
	codexStatuslineServer = "covey-statusline"
	codexStatuslineTool   = "covey_statusline"
	codexStatuslineURI    = "ui://covey/statusline"
	codexStatusMetaKey    = "com.openai/codex-statusline-state"
	// codexStatuslineFeature is Codex's /experimental switch ("Custom status line").
	codexStatuslineFeature = "tui_extensions_statusline"
)

// codexSnapshot is the part of Codex's statusline snapshot Covey's line uses.
type codexSnapshot struct {
	Account struct {
		RateLimits []struct {
			LimitID   string           `json:"limit_id"`
			LimitName *string          `json:"limit_name"`
			Primary   *codexRateWindow `json:"primary_limit"`
			Secondary *codexRateWindow `json:"secondary_limit"`
		} `json:"rate_limits"`
	} `json:"account"`
	Thread struct {
		ID    string `json:"id"`
		Model struct {
			DisplayName    string `json:"display_name"`
			ID             string `json:"id"`
			ReasoningLevel string `json:"reasoning_level"`
		} `json:"model"`
		Workspace struct {
			Cwd string `json:"cwd"`
		} `json:"workspace"`
		Usage struct {
			Context struct {
				UsedPercentage *float64 `json:"used_percentage"`
			} `json:"context"`
		} `json:"usage"`
	} `json:"thread"`
}

type codexRateWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes *int64  `json:"window_minutes"`
	ResetsAt      *int64  `json:"resets_at"`
}

// limits turns Codex's rate limit windows into Covey's (5h, week, month or the window's own
// length), so the line shows them the way it shows every other agent's.
func (s codexSnapshot) limits() []agentchat.Limit {
	var out []agentchat.Limit
	for _, rl := range s.Account.RateLimits {
		for _, w := range []*codexRateWindow{rl.Primary, rl.Secondary} {
			if w == nil || w.WindowMinutes == nil {
				continue
			}
			l := agentchat.Limit{Window: codexWindowName(*w.WindowMinutes), UsedPercent: w.UsedPercent}
			if w.ResetsAt != nil {
				l.ResetsAt = *w.ResetsAt
			}
			out = append(out, l)
		}
	}
	return out
}

func codexWindowName(minutes int64) string {
	switch {
	case minutes > 0 && minutes <= 300:
		return "5h"
	case minutes > 300 && minutes <= 1440:
		return "day"
	case minutes > 1440 && minutes <= 7*1440:
		return "week"
	}
	return "month"
}

// codexStatusline keeps what the line needs from Covey for a few seconds: Codex reads the line
// about once a second, and the mode, quota and lock change far less often.
type codexStatusline struct {
	state   string
	account string // the Covey sign-in this Codex runs with ("" is the default)
	api     func(ctx context.Context, method, path string, out any) error

	mu      sync.Mutex
	at      time.Time
	cwd     string
	mode    string
	offline bool
	quota   []agentchat.Limit
	lock    string
}

func newCodexStatusline(state string) *codexStatusline {
	e := &mcpEnv{state: state}
	account := codexSigninFromEnv(os.Getenv)
	if account == "" {
		// Codex starts MCP servers with a filtered environment; the app server above has it.
		env, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", parentPID(os.Getpid())))
		account = codexSigninFromEnv(cliProc{environ: string(env)}.env)
	}
	return &codexStatusline{state: state, account: account,
		api: func(ctx context.Context, method, path string, out any) error {
			return e.chatAPI(ctx, method, path, nil, out)
		}}
}

// codexSigninFromEnv is the Covey sign-in of the Codex app server this provider runs under:
// Covey starts Codex with COVEY_CLI_ACCOUNT, and its sign-ins keep CODEX_HOME under
// agentchat/signins/codex/<name>.
func codexSigninFromEnv(getenv func(string) string) string {
	if a := getenv(agentchat.EnvCLIAccount); a != "" {
		return a
	}
	home := filepath.Clean(getenv("CODEX_HOME"))
	if filepath.Base(filepath.Dir(home)) == "codex" && filepath.Base(filepath.Dir(filepath.Dir(home))) == "signins" {
		return filepath.Base(home)
	}
	return ""
}

// covey refreshes the Covey part of the line (mode, the sign-in's quota, the folder's lock)
// when it is over five seconds old or the folder changed.
func (c *codexStatusline) covey(ctx context.Context, cwd, thread string) (mode string, offline bool, quota []agentchat.Limit, lock string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < 5*time.Second && c.cwd == cwd {
		return c.mode, c.offline, c.quota, c.lock
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	var dm struct{ Mode string }
	c.offline = c.api(ctx, http.MethodGet, agentchat.Prefix+"/mode", &dm) != nil
	c.mode = dm.Mode
	c.quota = nil
	if !c.offline {
		var q struct {
			Quotas []agentchat.Quota `json:"quotas"`
		}
		if c.api(ctx, http.MethodGet, agentchat.Prefix+"/quota?accounts=1", &q) == nil {
			for _, x := range q.Quotas {
				if x.Provider == "codex" && x.Account == c.account {
					c.quota = x.Limits
				}
			}
		}
	}
	c.lock = lockText(c.state, agentchat.CLISession{Cwd: cwd, NativeID: thread})
	c.cwd, c.at = cwd, time.Now()
	return c.mode, c.offline, c.quota, c.lock
}

// line is Covey's line for a snapshot, with the same parts and colours as statuslineText.
func (c *codexStatusline) line(ctx context.Context, s codexSnapshot, now time.Time) string {
	mode, offline, quota, lock := c.covey(ctx, s.Thread.Workspace.Cwd, s.Thread.ID)
	var in statuslineInput
	model := firstNonEmptyString(s.Thread.Model.DisplayName, s.Thread.Model.ID)
	in.Model, _ = json.Marshal(model)
	in.Effort, _ = json.Marshal(s.Thread.Model.ReasoningLevel)
	in.Ctx.Used = s.Thread.Usage.Context.UsedPercentage
	label := c.account
	if label == "" {
		label = "default"
	}
	st := agentchat.CLIStatus{Mode: mode}
	// Codex's own readout is the freshest; Covey's covers a thread that has not read it yet.
	if st.Limits = s.limits(); len(st.Limits) == 0 {
		st.Limits = quota
	}
	if offline {
		st.Mode = slDim + "covey: agent offline" + slReset
	}
	return statuslineText(agentchat.CLISession{AccountLabel: label}, st, in, lock, now)
}

var sgrRE = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// codexUITree turns the ANSI-coloured line into Codex's UI tree: one line of text whose
// coloured parts use the terminal theme's colours.
func codexUITree(line string) any {
	if strings.TrimSpace(sgrRE.ReplaceAllString(line, "")) == "" {
		return nil
	}
	var children []any
	color := ""
	add := func(text string) {
		if text == "" {
			return
		}
		if color == "" {
			children = append(children, text)
			return
		}
		children = append(children, map[string]any{"type": "text", "props": map[string]any{"color": color}, "children": []any{text}})
	}
	last := 0
	for _, m := range sgrRE.FindAllStringSubmatchIndex(line, -1) {
		add(line[last:m[0]])
		last = m[1]
		switch line[m[2]:m[3]] {
		case "31":
			color = "red"
		case "32":
			color = "green"
		case "33":
			color = "yellow"
		case "2":
			color = "status-metadata"
		default:
			color = ""
		}
	}
	add(line[last:])
	return map[string]any{"type": "text", "props": map[string]any{"maxLines": 1}, "children": children}
}

// codexStatuslineMCP serves the provider over stdio: newline-delimited JSON-RPC, one tool that
// advertises the statusline entrypoint and the resource Codex reads.
func codexStatuslineMCP(c *codexStatusline, in io.Reader, out io.Writer) error {
	var wmu sync.Mutex
	write := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	tool := map[string]any{
		"name":        codexStatuslineTool,
		"title":       "Covey",
		"description": "Covey's status line: sign-in, model, effort, what is left of the limits, context, interaction mode and project lock.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		"_meta":       map[string]any{"openai/ui": map[string]any{"entrypoints": []any{map[string]any{"type": "statusline", "resourceUri": codexStatuslineURI}}}},
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if json.Unmarshal(line, &m) != nil {
			write(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
			continue
		}
		result := func(v any) { write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": v}) }
		fail := func(code int, msg string) {
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": code, "message": msg}})
		}
		switch m.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			version := mcpProtocols[0]
			for _, v := range mcpProtocols {
				if v == p.ProtocolVersion {
					version = v
				}
			}
			result(map[string]any{"protocolVersion": version,
				"capabilities": map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
				"serverInfo":   map[string]any{"name": codexStatuslineServer, "title": "Covey status line", "version": protocol.AppVersion}})
		case "ping":
			result(map[string]any{})
		case "tools/list":
			result(map[string]any{"tools": []any{tool}})
		case "tools/call":
			result(map[string]any{"content": []any{map[string]any{"type": "text", "text": "Covey's status line is the resource " + codexStatuslineURI + "."}}})
		case "resources/list":
			result(map[string]any{"resources": []any{map[string]any{"name": "statusline", "uri": codexStatuslineURI, "mimeType": "application/json"}}})
		case "resources/templates/list":
			result(map[string]any{"resourceTemplates": []any{}})
		case "resources/read":
			var p struct {
				URI  string `json:"uri"`
				Meta struct {
					State json.RawMessage `json:"com.openai/codex-statusline-state"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.URI != codexStatuslineURI {
				fail(-32002, "unknown resource "+p.URI)
				continue
			}
			var snap codexSnapshot
			_ = json.Unmarshal(p.Meta.State, &snap)
			tree, _ := json.Marshal(codexUITree(c.line(context.Background(), snap, time.Now())))
			result(map[string]any{"contents": []any{map[string]any{"uri": codexStatuslineURI, "mimeType": "application/json", "text": string(tree)}}})
		case "notifications/initialized", "notifications/cancelled", "notifications/roots/list_changed":
		default:
			if len(m.ID) > 0 {
				fail(-32601, "method not found: "+m.Method)
			}
		}
	}
	return sc.Err()
}

// codexProviderValue is the tui.status_line_provider Covey writes (the TUI's /statusline
// picker writes the same; it is set directly because the picker's discovery waits for every
// MCP server and gives up after five seconds when many are configured).
const codexProviderValue = `{ server = "` + codexStatuslineServer + `", tool = "` + codexStatuslineTool + `" }`

// codexConfigs are the Codex config files the registry manages (~/.codex and ~/.codex-<name>),
// with symlinks resolved so a shared file is written once.
func codexConfigs(home string) (ids []string, files []string) {
	seen := map[string]bool{}
	for _, t := range mcpreg.Targets(home) {
		if t.Flavor != "codex" {
			continue
		}
		ids = append(ids, t.ID)
		p := t.Path
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	return ids, files
}

// installCodexStatusline registers Covey's provider for every Codex config, turns on Codex's
// custom status line and selects Covey's provider, keeping the previous selection.
func installCodexStatusline(state, home string) (string, error) {
	ids, files := codexConfigs(home)
	if len(files) == 0 {
		return "skipped (not installed)", nil
	}
	cmd, err := coveyCLIPath()
	if err != nil {
		return "", err
	}
	o := mcpreg.Options{Home: home, Hub: filepath.Join(home, ".afzl-covey")}
	r, err := mcpreg.Ensure(o)
	if err != nil {
		return "", err
	}
	agents := map[string]bool{}
	for _, id := range ids {
		agents[id] = true
	}
	want := mcpreg.Server{Def: mcpreg.Def{Command: cmd, Args: []string{"statusline", "codex-mcp"}}, Agents: agents}
	if cur, ok := r.Servers[codexStatuslineServer]; !ok || !mcpreg.Same(cur.Def, want.Def) || !maps.Equal(cur.Agents, agents) || cur.Removed {
		r.Servers[codexStatuslineServer] = want
		if err := mcpreg.Save(o.Hub, r); err != nil {
			return "", err
		}
		if _, err := mcpreg.Apply(o); err != nil {
			return "", err
		}
	}
	st := loadStatuslineState(state)
	changed := false
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		out := tomlSetKey(b, "features", codexStatuslineFeature, "true")
		prev := tomlGetKey(out, "tui", "status_line_provider")
		if prev != codexProviderValue {
			if prev != "" && f == files[0] {
				v, _ := json.Marshal(prev)
				st.Previous["codex"] = v
			}
			out = tomlSetKey(out, "tui", "status_line_provider", codexProviderValue)
		}
		if !bytes.Equal(out, b) {
			if err := writeConfigFile(f, out); err != nil {
				return "", err
			}
			changed = true
		}
	}
	if err := saveStatuslineState(state, st); err != nil {
		return "", err
	}
	if !changed {
		return "already covey", nil
	}
	return "installed (new Codex sessions show it)", nil
}

// uninstallCodexStatusline puts Codex's previous status line selection back and removes
// Covey's provider; the custom status line switch stays as the owner left it.
func uninstallCodexStatusline(state, home string) (string, error) {
	_, files := codexConfigs(home)
	st := loadStatuslineState(state)
	var prev string
	_ = json.Unmarshal(st.Previous["codex"], &prev)
	removed := false
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if tomlGetKey(b, "tui", "status_line_provider") != codexProviderValue {
			continue
		}
		if err := writeConfigFile(f, tomlSetKey(b, "tui", "status_line_provider", prev)); err != nil {
			return "", err
		}
		removed = true
	}
	o := mcpreg.Options{Home: home, Hub: filepath.Join(home, ".afzl-covey")}
	if r, err := mcpreg.Ensure(o); err == nil {
		if s, ok := r.Servers[codexStatuslineServer]; ok && !s.Removed {
			s.Removed = true
			r.Servers[codexStatuslineServer] = s
			if mcpreg.Save(o.Hub, r) == nil {
				_, _ = mcpreg.Apply(o)
			}
			removed = true
		}
	}
	delete(st.Previous, "codex")
	_ = saveStatuslineState(state, st)
	if !removed {
		return "not installed", nil
	}
	if prev != "" {
		return "restored the previous one", nil
	}
	return "removed", nil
}

// codexStatuslineInstalled reports whether Codex's config selects Covey's provider.
func codexStatuslineInstalled(home string) string {
	_, files := codexConfigs(home)
	if len(files) == 0 {
		return "not installed (no config file)"
	}
	b, _ := os.ReadFile(files[0])
	switch v := tomlGetKey(b, "tui", "status_line_provider"); v {
	case codexProviderValue:
		return "covey"
	case "":
		return "none"
	}
	return "its own"
}

// tomlTable finds a [table] header line and the end of its section (the next header).
func tomlTable(lines []string, table string) (head, end int) {
	head, end = -1, len(lines)
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "[") {
			continue
		}
		if head >= 0 {
			return head, i
		}
		if h, _, _ := strings.Cut(t, "#"); strings.TrimSpace(h) == "["+table+"]" {
			head = i
		}
	}
	return head, end
}

func tomlKeyLine(line, key string) bool {
	k, _, ok := strings.Cut(strings.TrimSpace(line), "=")
	return ok && strings.TrimSpace(k) == key
}

// tomlGetKey is a key's raw value in [table], "" when it is not set.
func tomlGetKey(b []byte, table, key string) string {
	lines := strings.Split(string(b), "\n")
	head, end := tomlTable(lines, table)
	for i := head + 1; head >= 0 && i < end; i++ {
		if tomlKeyLine(lines[i], key) {
			_, v, _ := strings.Cut(lines[i], "=")
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// tomlSetKey sets key = value (a raw TOML value) in [table], adding the table when it is
// missing; an empty value removes the key. Every other line stays as it was.
func tomlSetKey(b []byte, table, key, value string) []byte {
	lines := strings.Split(string(b), "\n")
	head, end := tomlTable(lines, table)
	if head < 0 {
		if value == "" {
			return b
		}
		s := strings.TrimRight(string(b), "\n")
		if s != "" {
			s += "\n\n"
		}
		return []byte(s + "[" + table + "]\n" + key + " = " + value + "\n")
	}
	for i := head + 1; i < end; i++ {
		if tomlKeyLine(lines[i], key) {
			if value == "" {
				lines = append(lines[:i], lines[i+1:]...)
			} else {
				lines[i] = key + " = " + value
			}
			return []byte(strings.Join(lines, "\n"))
		}
	}
	if value == "" {
		return b
	}
	lines = append(lines[:head+1], append([]string{key + " = " + value}, lines[head+1:]...)...)
	return []byte(strings.Join(lines, "\n"))
}
