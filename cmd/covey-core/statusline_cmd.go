// `covey statusline`: the status line Claude Code, Qwen Code, Antigravity and Codex show under their prompt when they run in a terminal, from Covey (sign-in, model, effort, what is left of the limits that apply to the model, interaction mode, project lock), registering the CLI session with Covey as it goes; `install` points those agents at it (Codex through its experimental status line provider) and still runs their previous status line command.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"covey/internal/agentchat"
)

const statuslineUsage = `statusline [--agent AGENT]       print the line (the agent runs it with its session JSON on stdin)
statusline install [AGENT|all]   point claude, qwen, agy and codex at Covey's status line
statusline uninstall [AGENT|all] restore the agents' previous status lines
statusline off | on              stop or resume installing it when Covey starts
statusline status                where it is installed
statusline codex-mcp             the provider Codex runs (its custom status line, experimental)`

// statuslineAgent is where an agent keeps its status line setting.
type statuslineAgent struct {
	ID   string
	File string   // settings.json under HOME
	Path []string // keys down to the statusLine object
}

func statuslineAgents(home string) []statuslineAgent {
	return []statuslineAgent{
		{"claude", filepath.Join(home, ".claude", "settings.json"), []string{"statusLine"}},
		{"qwen", filepath.Join(home, ".qwen", "settings.json"), []string{"ui", "statusLine"}},
		{"agy", filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), []string{"statusLine"}},
	}
}

// statuslineState remembers each agent's previous status line command, which Covey's line
// still runs (shown only when the agent is offline), and whether the owner turned installing off.
type statuslineState struct {
	Off      bool                       `json:"off,omitempty"`
	Previous map[string]json.RawMessage `json:"previous,omitempty"` // the whole previous statusLine value
}

func statuslineStatePath(state string) string { return filepath.Join(state, "statusline.json") }

func loadStatuslineState(state string) statuslineState {
	var st statuslineState
	if b, err := os.ReadFile(statuslineStatePath(state)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Previous == nil {
		st.Previous = map[string]json.RawMessage{}
	}
	return st
}

func saveStatuslineState(state string, st statuslineState) error {
	b, _ := json.MarshalIndent(st, "", "  ")
	_ = os.MkdirAll(state, 0o700)
	return writeFileAtomic(statuslineStatePath(state), b)
}

func statuslineCommand(state string, a []string) error {
	agent := ""
	if len(a) >= 2 && a[0] == "--agent" {
		agent, a = a[1], a[2:]
	}
	if len(a) == 0 {
		fmt.Println(renderStatusline(state, agent, os.Stdin))
		return nil
	}
	home, _ := os.UserHomeDir()
	pick := func(arg []string) ([]statuslineAgent, error) {
		all := statuslineAgents(home)
		if len(arg) == 0 || arg[0] == "all" {
			return all, nil
		}
		for _, x := range all {
			if x.ID == arg[0] {
				return []statuslineAgent{x}, nil
			}
		}
		if arg[0] == "codex" {
			return nil, nil
		}
		return nil, fmt.Errorf("no status line for %q (claude, qwen, agy, codex)", arg[0])
	}
	switch a[0] {
	case "install", "uninstall":
		agents, err := pick(a[1:])
		if err != nil {
			return err
		}
		out := map[string]string{}
		for _, x := range agents {
			var res string
			if a[0] == "install" {
				res, err = installStatusline(state, x, true)
			} else {
				res, err = uninstallStatusline(state, x)
			}
			if err != nil {
				res = "error: " + err.Error()
			}
			out[x.ID] = res
		}
		if len(a) < 2 || a[1] == "all" || a[1] == "codex" {
			var res string
			if a[0] == "install" {
				res, err = installCodexStatusline(state, home)
			} else {
				res, err = uninstallCodexStatusline(state, home)
			}
			if err != nil {
				res = "error: " + err.Error()
			}
			out["codex"] = res
		}
		return output(out)
	case "off", "on":
		st := loadStatuslineState(state)
		st.Off = a[0] == "off"
		if err := saveStatuslineState(state, st); err != nil {
			return err
		}
		if st.Off {
			for _, x := range statuslineAgents(home) {
				_, _ = uninstallStatusline(state, x)
			}
			_, _ = uninstallCodexStatusline(state, home)
		} else {
			ensureStatuslines(state)
		}
		return output(map[string]bool{"installing": !st.Off})
	case "status":
		out := map[string]any{"installing": !loadStatuslineState(state).Off, "codex": codexStatuslineInstalled(home)}
		for _, x := range statuslineAgents(home) {
			b, err := os.ReadFile(x.File)
			switch {
			case err != nil:
				out[x.ID] = "not installed (no settings file)"
			default:
				raw, _, _ := jsonPathGet(b, x.Path)
				if isCoveyStatusline(raw) {
					out[x.ID] = "covey"
				} else if len(raw) > 0 {
					out[x.ID] = "its own"
				} else {
					out[x.ID] = "none"
				}
			}
		}
		return output(out)
	case "codex-mcp":
		return codexStatuslineMCP(newCodexStatusline(state), os.Stdin, os.Stdout)
	case "-h", "--help", "help":
		fmt.Println(statuslineUsage)
		return nil
	}
	return errors.New(statuslineUsage)
}

// statuslinePath is the PATH used to find the `covey` command for agents' configs (the agent
// sets the terminals' PATH, which on Android is Termux's).
var statuslinePath string

// statuslineCmd is the command an agent runs for Covey's status line.
func statuslineCmd(state, agent string) string {
	for _, dir := range filepath.SplitList(firstNonEmptyString(statuslinePath, os.Getenv("PATH"))) {
		if p := filepath.Join(dir, "covey"); dir != "" && isExecutable(p) {
			return shellQuote(p) + " statusline --agent " + agent
		}
	}
	if p, err := exec.LookPath("covey"); err == nil {
		return shellQuote(p) + " statusline --agent " + agent
	}
	exe, _ := os.Executable()
	return shellQuote(exe) + " --state " + shellQuote(state) + " statusline --agent " + agent
}

func isCoveyStatusline(raw json.RawMessage) bool {
	var v struct{ Command string }
	return json.Unmarshal(raw, &v) == nil && strings.Contains(v.Command, "statusline --agent")
}

// installStatusline sets the agent's status line to Covey's, keeping the previous one to run
// as well (its output shows only when the Covey agent is offline). Agents that are not installed (no settings folder) are left alone.
func installStatusline(state string, x statuslineAgent, force bool) (string, error) {
	if _, err := os.Stat(filepath.Dir(x.File)); err != nil {
		return "skipped (not installed)", nil
	}
	b, err := os.ReadFile(x.File)
	if errors.Is(err, os.ErrNotExist) {
		b, err = []byte("{}\n"), nil
	}
	if err != nil {
		return "", err
	}
	old, _, err := jsonPathGet(b, x.Path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", x.File, err)
	}
	if isCoveyStatusline(old) {
		return "already covey", nil
	}
	want := map[string]any{"type": "command", "command": statuslineCmd(state, x.ID)}
	switch x.ID {
	case "claude":
		want["padding"] = 0
	case "qwen":
		want["refreshInterval"] = 30
		want["respectUserColors"] = true
	case "agy":
		want["enabled"] = true
		want["stack_with_default"] = true
		var prev map[string]any
		if json.Unmarshal(old, &prev) == nil {
			for _, k := range []string{"enabled", "stack_with_default"} {
				if v, ok := prev[k]; ok {
					want[k] = v
				}
			}
		}
	}
	st := loadStatuslineState(state)
	if len(bytes.TrimSpace(old)) > 0 && string(bytes.TrimSpace(old)) != "null" {
		st.Previous[x.ID] = append(json.RawMessage(nil), old...)
	} else {
		delete(st.Previous, x.ID)
	}
	out, err := jsonPathSet(b, x.Path, want)
	if err != nil {
		return "", fmt.Errorf("%s: %w", x.File, err)
	}
	if err := saveStatuslineState(state, st); err != nil {
		return "", err
	}
	if err := writeConfigFile(x.File, out); err != nil {
		return "", err
	}
	if st.Previous[x.ID] != nil {
		return "installed (the previous one still runs)", nil
	}
	return "installed", nil
}

// uninstallStatusline puts the agent's previous status line back (or removes Covey's).
func uninstallStatusline(state string, x statuslineAgent) (string, error) {
	b, err := os.ReadFile(x.File)
	if err != nil {
		return "not installed", nil
	}
	cur, _, err := jsonPathGet(b, x.Path)
	if err != nil || !isCoveyStatusline(cur) {
		return "not covey's", err
	}
	st := loadStatuslineState(state)
	var prev any
	if raw := st.Previous[x.ID]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &prev)
	}
	out, err := jsonPathSet(b, x.Path, prev)
	if err != nil {
		return "", err
	}
	if err := writeConfigFile(x.File, out); err != nil {
		return "", err
	}
	delete(st.Previous, x.ID)
	_ = saveStatuslineState(state, st)
	if prev != nil {
		return "restored the previous one", nil
	}
	return "removed", nil
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// ensureStatuslines installs Covey's status line for every installed agent, unless the owner
// turned it off (`covey statusline off`). The agent runs it when it starts, with the
// terminals' HOME and PATH.
func ensureStatuslines(state string) { ensureStatuslinesIn(state, "") }

func ensureStatuslinesIn(state, home string) {
	if loadStatuslineState(state).Off {
		return
	}
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return
		}
	}
	for _, x := range statuslineAgents(home) {
		if _, err := installStatusline(state, x, false); err != nil {
			fmt.Fprintln(os.Stderr, "covey statusline:", x.ID, err)
		}
	}
	if _, err := installCodexStatusline(state, home); err != nil {
		fmt.Fprintln(os.Stderr, "covey statusline: codex", err)
	}
}

// writeConfigFile replaces an agent's settings file atomically, keeping its permissions.
func writeConfigFile(path string, b []byte) error {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := writeFileAtomic(path, b); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

// --- the line ---

// statuslineInput is what the agents pass on stdin (Claude Code's fields; Qwen and
// Antigravity send the same names or their camelCase forms).
type statuslineInput struct {
	SessionID      string `json:"session_id"`
	SessionIDCamel string `json:"sessionId"`
	Transcript     string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	Workspace      struct {
		Current string `json:"current_dir"`
	} `json:"workspace"`
	Model  json.RawMessage `json:"model"`
	Effort json.RawMessage `json:"effort"` // Claude: {"level": "high"}
	Ctx    struct {
		Used *float64 `json:"used_percentage"`
	} `json:"context_window"`
}

func (in statuslineInput) model() string {
	var s string
	if json.Unmarshal(in.Model, &s) == nil {
		return s
	}
	var m struct {
		ID      string `json:"id"`
		Display string `json:"display_name"`
	}
	_ = json.Unmarshal(in.Model, &m)
	return firstNonEmptyString(m.Display, m.ID)
}

// effort is the reasoning effort the agent reports: Claude's effort.level, Antigravity's
// model.effort.
func (in statuslineInput) effort() string {
	var e struct {
		Level string `json:"level"`
	}
	if json.Unmarshal(in.Effort, &e) == nil && e.Level != "" {
		return e.Level
	}
	var s string
	if json.Unmarshal(in.Effort, &s) == nil && s != "" {
		return s
	}
	var m struct {
		Effort string `json:"effort"`
	}
	_ = json.Unmarshal(in.Model, &m)
	return m.Effort
}

// renderStatusline builds the line. Covey's part is the whole line; the agent's previous status
// line command still runs (it may record telemetry) and is shown only when Covey has nothing.
func renderStatusline(state, agent string, stdin io.Reader) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	raw, _ := io.ReadAll(io.LimitReader(stdin, 1<<20))
	var in statuslineInput
	_ = json.Unmarshal(raw, &in)

	prevc := make(chan string, 1)
	go func() { prevc <- runPreviousStatusline(ctx, state, agent, raw) }()

	covey := coveyStatusline(ctx, state, agent, in)
	prev := <-prevc
	if covey == "" {
		return prev
	}
	return covey
}

func runPreviousStatusline(ctx context.Context, state, agent string, stdin []byte) string {
	if agent == "" {
		return ""
	}
	var prev struct {
		Command string `json:"command"`
		Type    string `json:"type"`
	}
	if json.Unmarshal(loadStatuslineState(state).Previous[agent], &prev) != nil || prev.Command == "" ||
		prev.Type != "" && prev.Type != "command" || strings.Contains(prev.Command, "statusline --agent") {
		return ""
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", prev.Command)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.WaitDelay = 200 * time.Millisecond
	out, _ := cmd.Output()
	return strings.TrimRight(strings.SplitN(string(out), "\n", 2)[0], "\r ")
}

const (
	slDim   = "\x1b[2m"
	slReset = "\x1b[0m"
	slRed   = "\x1b[31m"
	slAmber = "\x1b[33m"
	slGreen = "\x1b[32m"
)

func coveyStatusline(ctx context.Context, state, agent string, in statuslineInput) string {
	e := &mcpEnv{state: state}
	p, ok := findCLIAgent(os.Getpid())
	if !ok {
		return ""
	}
	reg := cliRegistration(p)
	reg.NativeID = firstNonEmptyString(in.SessionID, in.SessionIDCamel)
	reg.Transcript = in.Transcript
	reg.Model = in.model()
	if d := firstNonEmptyString(in.Workspace.Current, in.Cwd); d != "" {
		reg.Cwd = d
	}
	var s agentchat.CLISession
	if err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/cli", reg, &s); err != nil {
		return slDim + "covey: agent offline" + slReset
	}
	var st agentchat.CLIStatus
	_ = e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/cli/"+s.ID+"/status", nil, &st)
	return statuslineText(s, st, in, lockText(state, s), time.Now())
}

// statuslineText is the line: sign-in · model · effort · what is left of each limit that applies
// to this model, with its reset · context when it fills up · mode · project lock. The agent shows
// its own approval mode (Claude's "bypass permissions", Qwen's "YOLO mode"), so Covey does not.
func statuslineText(s agentchat.CLISession, st agentchat.CLIStatus, in statuslineInput, lock string, now time.Time) string {
	var parts []string
	if s.AccountLabel != "" {
		parts = append(parts, s.AccountLabel)
	}
	model := firstNonEmptyString(in.model(), s.Model)
	if model != "" {
		parts = append(parts, model)
	}
	// Antigravity names the effort in the model ("Gemini 3.8 Flash (High)").
	if eff := in.effort(); eff != "" && !strings.Contains(strings.ToLower(model), strings.ToLower(eff)) {
		parts = append(parts, eff)
	}
	if l := limitsText(st.Limits, model, now); l != "" {
		parts = append(parts, l)
	}
	if u := in.Ctx.Used; u != nil && *u >= 50 {
		color := slAmber
		if *u >= 80 {
			color = slRed
		}
		parts = append(parts, fmt.Sprintf("ctx %s%d%%%s", color, int(math.Round(*u)), slReset))
	}
	if st.Mode != "" {
		parts = append(parts, st.Mode)
	}
	if lock != "" {
		parts = append(parts, lock)
	}
	return strings.Join(parts, " · ")
}

// limitAppliesTo reports whether a limit window counts for the model. Windows named for a model
// group ("week · Opus", "5h · Gemini", "week · other models") count only for that group; plain
// windows ("5h", "week", "month") count for every model. An unknown model keeps them all.
func limitAppliesTo(window, model string) bool {
	_, group, ok := strings.Cut(window, "·")
	if !ok || model == "" {
		return true
	}
	group = strings.ToLower(strings.TrimSpace(group))
	model = strings.ToLower(model)
	if group == "other models" {
		return !strings.Contains(model, "gemini") && !strings.Contains(model, "argon")
	}
	return strings.Contains(model, group)
}

// limitsText shows what is left of each window length that applies to the model, the tightest
// one when several do ("5h 22% left ↻2h · wk 93% left ↻4d 6h"), each with its reset.
func limitsText(limits []agentchat.Limit, model string, now time.Time) string {
	type w struct {
		label string
		used  float64
		reset int64
		order int
	}
	best := map[string]w{}
	for _, l := range limits {
		if !limitAppliesTo(l.Window, model) {
			continue
		}
		head := strings.TrimSpace(strings.SplitN(l.Window, "·", 2)[0])
		label, order := head, 9
		switch {
		case strings.HasPrefix(head, "5h") || strings.Contains(head, "hour"):
			label, order = "5h", 0
		case strings.HasPrefix(head, "week") || strings.HasPrefix(head, "7d"):
			label, order = "wk", 1
		case strings.HasPrefix(head, "month"):
			label, order = "mo", 2
		}
		if b, ok := best[label]; !ok || l.UsedPercent > b.used {
			best[label] = w{label, l.UsedPercent, l.ResetsAt, order}
		}
	}
	list := make([]w, 0, len(best))
	for _, b := range best {
		list = append(list, b)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].order != list[j].order {
			return list[i].order < list[j].order
		}
		return list[i].label < list[j].label
	})
	var out []string
	for _, b := range list {
		left := max(0, 100-int(math.Round(b.used)))
		color := slGreen
		switch {
		case left <= 10:
			color = slRed
		case left <= 30:
			color = slAmber
		}
		s := fmt.Sprintf("%s %s%d%% left%s", b.label, color, left, slReset)
		if b.reset > now.Unix() {
			s += " ↻" + shortDuration(time.Unix(b.reset, 0).Sub(now))
		}
		out = append(out, s)
	}
	return strings.Join(out, " · ")
}

func shortDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		if h := int(d.Hours()) % 24; h > 0 {
			return fmt.Sprintf("%dd %dh", int(d.Hours()/24), h)
		}
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", max(1, int(d.Minutes())))
}

// lockText shows the project lock of the session's folder (or a parent): held here, or by
// which agent.
func lockText(state string, s agentchat.CLISession) string {
	dir := s.Cwd
	home, _ := os.UserHomeDir()
	for i := 0; dir != "" && dir != "/" && dir != home && i < 12; i++ {
		_, lockPath, _ := projectLockPaths(state, dir)
		if b, err := os.ReadFile(lockPath); err == nil {
			var c projectLockClaim
			if json.Unmarshal(b, &c) != nil {
				return ""
			}
			if c.CoveyChatID == s.ID || s.NativeID != "" && c.ChatSessionID == s.NativeID {
				return slGreen + "lock ✓" + slReset
			}
			return slAmber + "locked: " + firstNonEmptyString(c.AgentName, "another agent") + slReset
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// --- surgical JSON edits: only the value at the path changes; every other byte stays ---

// jsonMember finds key in the object b: the value's byte range, or where a new member goes.
func jsonMember(b []byte, key string) (start, end int, found bool, lastEnd int, err error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	t, err := dec.Token()
	if err != nil {
		return 0, 0, false, 0, err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return 0, 0, false, 0, errors.New("not a JSON object")
	}
	lastEnd = -1
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return 0, 0, false, 0, err
		}
		k, _ := kt.(string)
		off := int(dec.InputOffset())
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return 0, 0, false, 0, err
		}
		e := int(dec.InputOffset())
		s := off
		for s < e && (b[s] == ' ' || b[s] == '\t' || b[s] == '\n' || b[s] == '\r' || b[s] == ':') {
			s++
		}
		if k == key {
			return s, e, true, e, nil
		}
		lastEnd = e
	}
	return 0, 0, false, lastEnd, nil
}

func jsonPathGet(b []byte, path []string) (json.RawMessage, bool, error) {
	cur := b
	for _, k := range path {
		s, e, found, _, err := jsonMember(cur, k)
		if err != nil || !found {
			return nil, false, err
		}
		cur = cur[s:e]
	}
	return json.RawMessage(cur), true, nil
}

// jsonPathSet sets (or, for nil, removes) the value at path, creating objects on the way.
func jsonPathSet(b []byte, path []string, value any) ([]byte, error) {
	return jsonSet(b, path, value, "  ")
}

func jsonSet(b []byte, path []string, value any, indent string) ([]byte, error) {
	s, e, found, lastEnd, err := jsonMember(b, path[0])
	if err != nil {
		return nil, err
	}
	var val []byte
	if len(path) > 1 {
		inner := []byte("{}")
		if found {
			inner = b[s:e]
		} else if value == nil {
			return b, nil
		}
		if val, err = jsonSet(inner, path[1:], value, indent+"  "); err != nil {
			return nil, err
		}
	} else if value != nil {
		if val, err = json.MarshalIndent(value, indent, "  "); err != nil {
			return nil, err
		}
	}
	key, _ := json.Marshal(path[0])
	switch {
	case found && val != nil:
		return append(append(append([]byte{}, b[:s]...), val...), b[e:]...), nil
	case found:
		// Remove the member with its key and one separating comma.
		ks := bytes.LastIndex(b[:s], key)
		i, j := ks, e
		for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
			j++
		}
		if j < len(b) && b[j] == ',' {
			j++
		} else {
			// The last member: drop the comma before it, keep what follows.
			j = e
			for i > 0 && (b[i-1] == ' ' || b[i-1] == '\t' || b[i-1] == '\n' || b[i-1] == '\r') {
				i--
			}
			if i > 0 && b[i-1] == ',' {
				i--
			}
		}
		return append(append([]byte{}, b[:i]...), b[j:]...), nil
	case val == nil:
		return b, nil
	case lastEnd < 0:
		close := bytes.LastIndexByte(b, '}')
		member := "\n" + indent + string(key) + ": " + string(val) + "\n" + indent[:len(indent)-2]
		return append(append([]byte(string(b[:bytes.IndexByte(b, '{')+1])), member...), b[close:]...), nil
	}
	member := ",\n" + indent + string(key) + ": " + string(val)
	return append(append(append([]byte{}, b[:lastEnd]...), member...), b[lastEnd:]...), nil
}

// envValueOf reads NAME from an environment list.
func envValueOf(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], name+"="); ok {
			return v
		}
	}
	return ""
}
