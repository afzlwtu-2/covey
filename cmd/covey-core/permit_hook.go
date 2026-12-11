// Claude Code's PermissionRequest hook: approves the safety-check prompts bypassPermissions still raises when the owner is unattended, and otherwise rings the tmux pane and alerts at once.
package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/agentwatch"
	"covey/internal/alerts"
)

type claudePermission struct {
	Event  string          `json:"hook_event_name"`
	Tool   string          `json:"tool_name"`
	Input  json.RawMessage `json:"tool_input"`
	Mode   string          `json:"permission_mode"`
	Cwd    string          `json:"cwd"`
	Reason string          `json:"decision_reason"`
}

// claudePermissionHook handles raw when it is a PermissionRequest event (handled is false
// otherwise). Its stdout is Claude's hook output, so it prints only a decision or nothing.
func claudePermissionHook(state string, raw []byte) (handled bool, err error) {
	var ev claudePermission
	if json.Unmarshal(raw, &ev) != nil || ev.Event != "PermissionRequest" {
		return false, nil
	}
	home, _ := os.UserHomeDir()
	mode := agentchat.ReadInteractionMode(state, home)
	summary := permissionSummary(ev)
	if mode == agentchat.ModeUnattended && ev.Mode == "bypassPermissions" {
		allow, refused := agentchat.AutoPermit(ev.Tool, ev.Input, home)
		decision := map[string]any{"behavior": "allow"}
		if !allow {
			decision = map[string]any{"behavior": "deny", "message": refused}
		}
		logPermit(state, ev, allow, summary)
		out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PermissionRequest", "decision": decision}})
		_, err = os.Stdout.Write(append(out, '\n'))
		if !allow {
			queuePermissionAlert(state, ev, alerts.KindInfo, "Covey refused a removal for Claude", refused)
		}
		return true, err
	}
	// Attended, or Claude is not in YOLO: the dialog stays for the owner. Ring the pane (tmux
	// marks the window) and alert paired devices even while someone is attached.
	ringPane()
	al := queuePermissionAlert(state, ev, alerts.KindApproval, "Claude needs your approval", summary)
	desktopAlert(al)
	return true, nil
}

func permissionSummary(ev claudePermission) string {
	var in map[string]any
	_ = json.Unmarshal(ev.Input, &in)
	detail := ""
	for _, k := range []string{"command", "file_path", "notebook_path", "url", "pattern"} {
		if v, ok := in[k].(string); ok && v != "" {
			detail = v
			break
		}
	}
	s := ev.Tool
	if detail != "" {
		s += ": " + detail
	}
	if ev.Reason != "" {
		s += "\n" + ev.Reason
	}
	return alerts.Clip(s, 600, true)
}

func logPermit(state string, ev claudePermission, allow bool, summary string) {
	line, _ := json.Marshal(map[string]any{"at": time.Now().UTC().Format(time.RFC3339), "agent": "claude",
		"cwd": ev.Cwd, "allowed": allow, "request": summary})
	path := filepath.Join(alerts.Dir(state), "auto-permit.jsonl")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	}
}

// ringPane writes a bell to the tmux pane's terminal, so tmux flags the window (and rings if the
// owner's terminal does).
func ringPane() {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" || os.Getenv("TMUX") == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane, "#{pane_tty}").Output()
	if err != nil {
		return
	}
	tty := strings.TrimSpace(string(out))
	if !strings.HasPrefix(tty, "/dev/") {
		return
	}
	if f, err := os.OpenFile(tty, os.O_WRONLY|syscallNoCTTY, 0); err == nil {
		_, _ = f.Write([]byte("\a"))
		_ = f.Close()
	}
	_ = exec.CommandContext(ctx, "tmux", "display-message", "-t", pane, "Claude needs your approval").Run()
}

func queuePermissionAlert(state string, ev claudePermission, kind, title, body string) alerts.Alert {
	al := alerts.Alert{Source: "claude", Kind: kind, Title: title, Body: body, Cwd: ev.Cwd}
	if p := filepath.Base(ev.Cwd); ev.Cwd != "" && p != "/" && p != "." {
		al.Title += " · " + p
	}
	if host, err := os.Hostname(); err == nil {
		al.Host = host
	}
	socket := ""
	if pane := os.Getenv("TMUX_PANE"); pane != "" && os.Getenv("TMUX") != "" {
		al.Session, al.Window, al.Pane, _ = tmuxContext(pane)
		socket = agentwatch.SocketFromEnv(os.Getenv("TMUX"))
	}
	al.Agent = agentwatch.Key(socket, al.Pane, al.Source, al.Cwd)
	id := ""
	if len(agentwatch.ActiveSubscribers(state)) > 0 {
		if q, err := alerts.Queue(state, al); err == nil {
			id = q.ID
		}
	}
	if kind == alerts.KindApproval {
		_, _ = agentwatch.Record(state, agentwatch.Agent{Key: al.Agent, Source: al.Source, Status: agentwatch.Waiting,
			Title: al.Title, Body: body, Host: al.Host, Cwd: al.Cwd, Session: al.Session, Window: al.Window,
			Pane: al.Pane, Socket: socket, AlertID: id})
	}
	return al
}
