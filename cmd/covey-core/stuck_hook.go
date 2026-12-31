//go:build !slim || agents || mcp

// `covey stuck`: the repeated-failure check for agent CLIs in a terminal. `hook` is the Claude Code hook (PostToolUse and PostToolUseFailure) that reports each finished tool call to the running agent and, once the same failure comes back, tells Claude to stop retrying it; `install`/`uninstall` add or remove that hook in ~/.claude/settings.json; plain `covey stuck` prints which models got stuck.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/agentchat"
	gwsocket "covey/internal/netgw/socket"
)

const stuckUsage = `stuck                     which agents and models got stuck on a repeated failure
stuck hook                the Claude Code hook (reads the hook's JSON on stdin)
stuck install|uninstall   add or remove the hook in ~/.claude/settings.json
stuck off|on              stop or resume installing it when Covey starts`

// stuckHookEvents are the Claude Code hook events Covey's hook runs on.
var stuckHookEvents = []string{"PostToolUse", "PostToolUseFailure"}

func stuckCommand(state string, a []string, stdin io.Reader, stdout io.Writer) error {
	if len(a) == 0 {
		return chatCommand(state, []string{"chat", "get", agentchat.Prefix + "/stuck"}, nil)
	}
	home, _ := os.UserHomeDir()
	switch a[0] {
	case "hook":
		return stuckHook(state, stdin, stdout)
	case "install":
		msg, err := installStuckHook(state, filepath.Join(home, ".claude", "settings.json"))
		if err == nil {
			fmt.Fprintln(stdout, "claude:", msg)
		}
		return err
	case "uninstall":
		msg, err := uninstallStuckHook(filepath.Join(home, ".claude", "settings.json"))
		if err == nil {
			fmt.Fprintln(stdout, "claude:", msg)
		}
		return err
	case "off", "on":
		st := loadStatuslineState(state)
		st.HookOff = a[0] == "off"
		return saveStatuslineState(state, st)
	}
	return errors.New(stuckUsage)
}

// claudeHookInput is the part of Claude Code's hook JSON the check needs.
type claudeHookInput struct {
	Session   string          `json:"session_id"`
	Cwd       string          `json:"cwd"`
	Event     string          `json:"hook_event_name"`
	Tool      string          `json:"tool_name"`
	Input     json.RawMessage `json:"tool_input"`
	Error     string          `json:"error"`
	Interrupt bool            `json:"is_interrupt"`
}

// stuckHook reports one tool call and prints Claude Code's hook reply when the agent repeats a
// failure. It never fails the hook: without the agent, or on any error, it prints nothing.
func stuckHook(state string, stdin io.Reader, stdout io.Writer) error {
	if os.Getenv("COVEY_CHAT_ID") != "" {
		return nil // a Covey chat: the agent watches its tool calls itself
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil {
		return nil
	}
	var in claudeHookInput
	if json.Unmarshal(raw, &in) != nil || in.Session == "" || in.Tool == "" || in.Interrupt {
		return nil
	}
	call := agentchat.CLIToolCall{Agent: "claude", Session: in.Session, Cwd: in.Cwd, Tool: in.Tool,
		Failed: in.Event == "PostToolUseFailure", Output: in.Error}
	var input struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(in.Input, &input)
	call.Command = input.Command
	body, _ := json.Marshal(call)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d gwsocket.Dialer
		return d.DialContext(ctx, "unix", chatSocket(state))
	}}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://covey"+agentchat.Prefix+"/stuck/observe", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var reply agentchat.CLIStuckReply
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply) != nil || reply.Note == "" {
		return nil
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": in.Event, "additionalContext": reply.Note}})
	_, _ = stdout.Write(append(out, '\n'))
	return nil
}

func stuckHookCmd(state string) string {
	cmd := statuslineCmd(state, "claude")
	return strings.TrimSuffix(cmd, " statusline --agent claude") + " stuck hook"
}

func isCoveyStuckHook(h any) bool {
	m, ok := h.(map[string]any)
	if !ok {
		return false
	}
	for _, x := range asList(m["hooks"]) {
		if c, ok := x.(map[string]any); ok && strings.HasSuffix(fmt.Sprint(c["command"]), " stuck hook") {
			return true
		}
	}
	return false
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// installStuckHook adds Covey's hook to Claude Code's PostToolUse and PostToolUseFailure
// hooks, keeping every other hook. Claude Code that is not installed is left alone.
func installStuckHook(state, file string) (string, error) {
	if _, err := os.Stat(filepath.Dir(file)); err != nil {
		return "skipped (not installed)", nil
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		b, err = []byte("{}\n"), nil
	}
	if err != nil {
		return "", err
	}
	changed := false
	for _, ev := range stuckHookEvents {
		cur, _, err := jsonPathGet(b, []string{"hooks", ev})
		if err != nil {
			return "", fmt.Errorf("%s: %w", file, err)
		}
		var list []any
		if len(bytes.TrimSpace(cur)) > 0 && json.Unmarshal(cur, &list) != nil {
			return "", fmt.Errorf("%s: hooks.%s is not a list", file, ev)
		}
		if !hasStuckHook(list) {
			list = append(list, map[string]any{"matcher": "*", "hooks": []any{
				map[string]any{"type": "command", "command": stuckHookCmd(state), "timeout": 5}}})
			if b, err = jsonPathSet(b, []string{"hooks", ev}, list); err != nil {
				return "", fmt.Errorf("%s: %w", file, err)
			}
			changed = true
		}
	}
	if !changed {
		return "already covey", nil
	}
	if err := writeConfigFile(file, b); err != nil {
		return "", err
	}
	return "installed", nil
}

func hasStuckHook(list []any) bool {
	for _, h := range list {
		if isCoveyStuckHook(h) {
			return true
		}
	}
	return false
}

// uninstallStuckHook removes Covey's hook and nothing else.
func uninstallStuckHook(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "not installed", nil
	}
	changed := false
	for _, ev := range stuckHookEvents {
		cur, found, err := jsonPathGet(b, []string{"hooks", ev})
		if err != nil || !found {
			continue
		}
		var list []any
		if json.Unmarshal(cur, &list) != nil {
			continue
		}
		var keep []any
		for _, h := range list {
			if !isCoveyStuckHook(h) {
				keep = append(keep, h)
			}
		}
		if len(keep) == len(list) {
			continue
		}
		var v any = keep
		if len(keep) == 0 {
			v = nil
		}
		if b, err = jsonPathSet(b, []string{"hooks", ev}, v); err != nil {
			return "", err
		}
		changed = true
	}
	if !changed {
		return "not covey's", nil
	}
	if err := writeConfigFile(file, b); err != nil {
		return "", err
	}
	return "removed", nil
}
