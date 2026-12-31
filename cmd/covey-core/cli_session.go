//go:build !slim || agents || mcp

// Finds the agent CLI (Claude Code, Codex, Qwen, Antigravity, Gemini, opencode) that a Covey MCP server or statusline runs under outside a Covey chat, and registers it with the Covey agent as a CLI session.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"covey/internal/agentchat"
)

// cliProc is an agent CLI's process.
type cliProc struct {
	PID      int
	Provider string
	Argv     []string
	environ  string // /proc/PID/environ, NUL-separated
}

func (p cliProc) env(key string) string {
	for _, kv := range strings.Split(p.environ, "\x00") {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// cliAgentOfArgv names the agent a command line runs: its program, or the script a node or
// Python interpreter runs (Qwen Code and npm installs are node scripts).
func cliAgentOfArgv(argv []string) string {
	for i, a := range argv {
		if i > 2 {
			break
		}
		if i > 0 && strings.HasPrefix(a, "-") {
			continue
		}
		low := strings.ToLower(a)
		switch {
		case strings.Contains(low, "/qwen-code/"):
			return "qwen"
		case strings.Contains(low, "@anthropic-ai/claude-code"):
			return "claude"
		case strings.Contains(low, "@openai/codex"):
			return "codex"
		case strings.Contains(low, "@google/gemini-cli"):
			return "gemini"
		}
		base := strings.TrimSuffix(filepath.Base(low), filepath.Ext(low))
		switch base {
		case "claude", "codex", "qwen", "agy", "gemini", "opencode":
			return base
		case "antigravity":
			return "agy"
		}
		if i == 0 && base != "node" && base != "bun" && base != "deno" && !strings.HasPrefix(base, "python") {
			return ""
		}
	}
	return ""
}

func procArgv(pid int) []string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
}

// findCLIAgent walks up from pid's parent to the agent CLI it runs under. An agent Covey runs
// in a chat (COVEY_CHAT_ID) is not a CLI session.
func findCLIAgent(pid int) (cliProc, bool) {
	for range 12 {
		pid = parentPID(pid)
		if pid <= 1 {
			return cliProc{}, false
		}
		argv := procArgv(pid)
		agent := cliAgentOfArgv(argv)
		if agent == "" {
			continue
		}
		env, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		p := cliProc{PID: pid, Provider: agent, Argv: argv, environ: string(env)}
		if p.env("COVEY_CHAT_ID") != "" || cliPrintMode(argv) {
			return cliProc{}, false
		}
		return p, true
	}
	return cliProc{}, false
}

// cliPrintMode is a one-shot run (`claude -p`, `codex exec`): a tool's helper, not a session.
func cliPrintMode(argv []string) bool {
	for i, a := range argv {
		if i == 0 {
			continue
		}
		if a == "-p" || a == "--print" || a == "exec" && i <= 2 {
			return true
		}
	}
	return false
}

// cliPermissions is "yolo" when the agent runs without approval prompts.
func cliPermissions(p cliProc) string {
	if v := p.env(agentchat.EnvCLIPermissions); v != "" {
		return v
	}
	for i, a := range p.Argv {
		next := ""
		if i+1 < len(p.Argv) {
			next = p.Argv[i+1]
		}
		switch {
		case a == "--dangerously-skip-permissions", a == "--dangerously-bypass-approvals-and-sandbox",
			a == "--yolo", a == "-y" && (p.Provider == "qwen" || p.Provider == "gemini"),
			a == "--approval-mode=yolo", a == "--approval-mode" && next == "yolo",
			a == "--permission-mode=bypassPermissions", a == "--permission-mode" && next == "bypassPermissions":
			return agentchat.CLIYOLO
		}
	}
	return ""
}

var cliConfigEnv = map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "qwen": "QWEN_HOME"}

// cliRegistration is what this process can tell Covey about the agent above it.
func cliRegistration(p cliProc) agentchat.CLIRegister {
	var r agentchat.CLIRegister
	r.PID, r.Provider = p.PID, p.Provider
	r.ID = agentchat.CLIID(p.PID)
	r.Account = p.env(agentchat.EnvCLIAccount)
	r.Permissions = cliPermissions(p)
	r.Chat = p.env(agentchat.EnvCLIChat)
	if p.Provider == "claude" {
		// Covey's Claude sign-ins keep only their credentials apart and share ~/.claude.
		r.ConfigDir = p.env("CLAUDE_SECURESTORAGE_CONFIG_DIR")
	}
	if k := cliConfigEnv[p.Provider]; k != "" && r.ConfigDir == "" {
		r.ConfigDir = p.env(k)
	}
	if cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", p.PID)); err == nil {
		r.Cwd = cwd
	}
	if f := strings.Fields(p.env("SSH_CONNECTION")); len(f) > 0 {
		r.Remote = f[0]
	}
	return r
}

// cliSession finds and registers the CLI session this MCP server serves (once; again when
// the agent restarted and forgot it). ok is false inside a Covey chat or outside any agent.
func (e *mcpEnv) cliSession(ctx context.Context) (agentchat.CLISession, bool) {
	if e.chat != "" || e.byKey { // who connects by key is not a process above this one
		return agentchat.CLISession{}, false
	}
	e.cliMu.Lock()
	defer e.cliMu.Unlock()
	if e.cliProc == nil {
		p, ok := findCLIAgent(os.Getpid())
		if !ok {
			e.cliProc = &cliProc{}
		} else {
			e.cliProc = &p
		}
	}
	if e.cliProc.PID == 0 {
		return agentchat.CLISession{}, false
	}
	var s agentchat.CLISession
	if e.cliCur.ID != "" && e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/cli/"+e.cliCur.ID+"/status", nil, &struct {
		Session *agentchat.CLISession `json:"session"`
	}{&s}) == nil {
		e.cliCur = s
		return s, true
	}
	if err := e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/cli", cliRegistration(*e.cliProc), &s); err != nil {
		return agentchat.CLISession{}, false
	}
	e.cliCur = s
	return s, true
}

// secretChat is the chat (or terminal grant) credential reads name: this chat, or the grant
// `covey agents` unlocked for the terminal this agent runs in.
func (e *mcpEnv) secretChat(ctx context.Context) string {
	if e.chat != "" {
		return e.chat
	}
	if g := strings.TrimSpace(os.Getenv("COVEY_SECRET_GRANT")); g != "" {
		return g
	}
	if _, ok := e.cliSession(ctx); ok {
		return e.cliProc.env("COVEY_SECRET_GRANT")
	}
	return ""
}

// cliAsk answers ask_user for an agent CLI. Unattended, Covey picks the recommended (first)
// option at once, as it does for chats. Attended, the owner is at the agent's own terminal,
// so the agent asks there with its own question tool.
func (e *mcpEnv) cliAsk(ctx context.Context, a map[string]any) (any, error) {
	var dm struct{ Mode string }
	_ = e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/mode", nil, &dm)
	mode := firstNonEmptyString(dm.Mode, agentchat.ModeUnattended)
	if mode == agentchat.ModeAttended {
		return agentchat.AskResult{State: "ask_in_terminal", Mode: mode,
			Hint: "The owner is at this agent's terminal: ask with your own question tool (AskUserQuestion, request_user_input, …) and wait for the answer."}, nil
	}
	q := agentchat.Question{Header: argString(a, "header"), Question: argString(a, "question")}
	first := ""
	if opts, ok := a["options"].([]any); ok && len(opts) > 0 {
		switch v := opts[0].(type) {
		case string:
			first = v
		case map[string]any:
			first = argString(v, "label")
		}
	}
	if opts, ok := a["options"].([]any); ok {
		for _, o := range opts {
			switch v := o.(type) {
			case string:
				q.Options = append(q.Options, agentchat.QOption{Label: v})
			case map[string]any:
				q.Options = append(q.Options, agentchat.QOption{Label: argString(v, "label"), Description: argString(v, "description")})
			}
		}
	}
	if answer, needed := agentchat.OwnerOnlyAnswer(q); needed {
		first = answer
	}
	if first == "" {
		return agentchat.AskResult{State: "cancelled", Mode: mode,
			Hint: "Unattended and no options: take the best authorized default and record it (DECISSIONS.md in a project)."}, nil
	}
	return agentchat.AskResult{State: "answered", Answer: first + " (chosen by Covey: unattended)", By: "covey", Mode: mode,
		Hint: "Covey chose for the owner; record this decision (DECISSIONS.md in a project)."}, nil
}

// ancestorAgent names the agent CLI that started this process (inside a Covey chat too).
func ancestorAgent(pid int) string {
	for range 8 {
		if pid = parentPID(pid); pid <= 1 {
			return ""
		}
		if a := cliAgentOfArgv(procArgv(pid)); a != "" {
			return a
		}
	}
	return ""
}
