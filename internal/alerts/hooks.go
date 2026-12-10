// Turns Claude Code hook events and Codex notify events into alerts.
package alerts

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

// ErrSilent marks an event that is deliberately not forwarded.
var ErrSilent = errors.New("not a user-facing event")

func project(cwd string) string {
	p := filepath.Base(strings.TrimSpace(cwd))
	if p == "." || p == "/" || p == "" {
		return ""
	}
	return p
}

// ClaudeWorkEvent reports whether a Claude Code hook event means the agent is at work (a prompt
// was submitted or a tool ran), and the directory it runs in.
func ClaudeWorkEvent(raw []byte) (bool, string) {
	var ev struct {
		Event string `json:"hook_event_name"`
		Cwd   string `json:"cwd"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return false, ""
	}
	switch ev.Event {
	case "UserPromptSubmit", "PreToolUse", "PostToolUse":
		return true, ev.Cwd
	}
	return false, ev.Cwd
}

// ClaudePrompt returns the text of a Claude Code UserPromptSubmit event, and whether raw is one.
func ClaudePrompt(raw []byte) (string, bool) {
	var ev struct {
		Event  string `json:"hook_event_name"`
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Event != "UserPromptSubmit" {
		return "", false
	}
	return ev.Prompt, true
}

// ParseClaudeHook builds an alert from a Claude Code Notification or Stop hook event (stdin JSON).
func ParseClaudeHook(raw []byte) (Alert, error) {
	var ev struct {
		Event   string `json:"hook_event_name"`
		Message string `json:"message"`
		Type    string `json:"notification_type"`
		Cwd     string `json:"cwd"`
		Active  bool   `json:"stop_hook_active"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return Alert{}, errors.New("invalid Claude hook event")
	}
	if ev.Event != "" && ev.Event != "Notification" && ev.Event != "Stop" && ev.Event != "SubagentStop" {
		return Alert{}, ErrSilent
	}
	a := Alert{Source: "claude", Body: ev.Message, Cwd: ev.Cwd}
	msg := strings.ToLower(ev.Message + " " + ev.Type)
	switch {
	case ev.Event == "Stop" || ev.Event == "SubagentStop":
		if ev.Event == "SubagentStop" || ev.Active {
			return Alert{}, ErrSilent
		}
		a.Kind, a.Title = KindDone, "Claude finished"
	case strings.Contains(msg, "idle"):
		// "Claude is waiting for your input" after 60 s idle repeats the Stop alert.
		return Alert{}, ErrSilent
	case strings.Contains(msg, "permission") || strings.Contains(msg, "approv"):
		a.Kind, a.Title = KindApproval, "Claude needs your approval"
	default:
		a.Kind, a.Title = KindQuestion, "Claude is waiting for you"
	}
	if p := project(ev.Cwd); p != "" {
		a.Title += " · " + p
	}
	return a, nil
}

// ParseCodexEvent builds an alert from the JSON argument Codex passes its notify program.
func ParseCodexEvent(raw string) (Alert, error) {
	var ev map[string]any
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return Alert{}, errors.New("invalid Codex event")
	}
	typ, _ := ev["type"].(string)
	msg, _ := ev["last-assistant-message"].(string)
	// Structured output (for example a title request) is not a human turn.
	if t := strings.TrimSpace(msg); strings.HasPrefix(t, "{") && json.Valid([]byte(t)) {
		return Alert{}, ErrSilent
	}
	a := Alert{Source: "codex", Body: msg}
	if cwd, ok := ev["cwd"].(string); ok {
		a.Cwd = cwd
	}
	switch {
	case typ == "agent-turn-complete":
		a.Kind, a.Title = KindDone, "Codex finished"
	case strings.Contains(typ, "approval"):
		a.Kind, a.Title = KindApproval, "Codex needs your approval"
	default:
		a.Kind, a.Title = KindQuestion, "Codex needs you"
	}
	if p := project(a.Cwd); p != "" {
		a.Title += " · " + p
	}
	return a, nil
}
