//go:build !slim || agents || mcp

// `covey notify`: queues alerts for subscribed paired devices, names a tmux tab after a Claude Code prompt (its prompt hook), and lists received alerts.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/tmuxtabs"
)

const notifyUsage = `notify [--title T] [--body B] [--kind approval|question|done|failed|info] [--source S] [--always]
notify --hook claude            Claude Code's prompt hook: names the tmux tab after the prompt
                                (other events are accepted and ignored)
notify --codex EVENT_JSON       accepted and ignored (terminal agent alerts were retired)
notify --bell                   accepted and ignored (terminal bells are not forwarded)
notify receive on|off           show alerts from paired devices on this device (default on)
notify status | inbox | dismiss ID|--all
Alerts go only to devices subscribed from their Agents tab (and not paused). Alerts from inside
tmux are sent only while you are away from that pane: nobody is attached to its session, or no
attached client has been used for 90 s. --always sends regardless.`

// awayAfter is how long attached tmux clients must be idle before an alert is sent.
const awayAfter = 90 * time.Second

func notifyCommand(state string, a []string) error {
	if len(a) >= 2 {
		switch a[1] {
		case "receive":
			if len(a) != 3 || (a[2] != "on" && a[2] != "off") {
				return errors.New("notify receive on|off")
			}
			on := a[2] == "on"
			if err := alerts.SaveSettings(state, alerts.Settings{Receive: &on}); err != nil {
				return err
			}
			return output(map[string]bool{"receive": on})
		case "status":
			out := map[string]any{"receive": alerts.LoadSettings(state).Receives()}
			if raw, err := os.ReadFile(alerts.SentPath(state)); err == nil && json.Valid(raw) {
				out["last_sent"] = json.RawMessage(raw)
			}
			if pending, err := os.ReadDir(alerts.OutboxDir(state)); err == nil {
				n := 0
				for _, e := range pending {
					if strings.HasSuffix(e.Name(), ".json") {
						n++
					}
				}
				out["queued"] = n
			}
			return output(out)
		case "inbox":
			hist := alerts.History(state)
			if hist == nil {
				hist = []alerts.Alert{}
			}
			return output(map[string]any{"alerts": hist})
		case "dismiss":
			if len(a) != 3 {
				return errors.New("notify dismiss ID|--all")
			}
			id := a[2]
			if id == "--all" {
				id = ""
			}
			if err := alerts.Dismiss(state, id); err != nil {
				return err
			}
			return output(map[string]string{"status": "dismissed"})
		}
	}
	var al alerts.Alert
	always := false
	for i := 1; i < len(a); i++ {
		val := func() string {
			if i+1 >= len(a) {
				return ""
			}
			i++
			return a[i]
		}
		switch a[i] {
		case "--title":
			al.Title = val()
		case "--body":
			al.Body = val()
		case "--source":
			al.Source = val()
		case "--kind":
			al.Kind = val()
		case "--always":
			always = true
		case "--bell":
			// A bare terminal bell says nothing about what is wanted; the agent's own hook
			// sends the specific alert. Accepted so existing helpers keep working.
			return output(map[string]string{"status": "ignored"})
		case "--hook":
			if val() != "claude" {
				return errors.New(notifyUsage)
			}
			// Terminal agent alerts were retired; the prompt still names the tmux tab. A hook
			// prints nothing (Claude adds a UserPromptSubmit hook's output to the conversation).
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil {
				return nil
			}
			if prompt, submitted := alerts.ClaudePrompt(raw); submitted && os.Getenv("TMUX") != "" {
				tmuxtabs.SetPanePrompt(os.Getenv("TMUX_PANE"), prompt)
			}
			return nil
		case "--codex":
			return output(map[string]string{"status": "ignored"})
		default:
			return errors.New(notifyUsage)
		}
	}
	if al.Title == "" && al.Body == "" {
		return errors.New(notifyUsage)
	}
	if al.Source == "" {
		al.Source = "shell"
	}
	if host, err := os.Hostname(); err == nil {
		al.Host = host
	}
	if al.Cwd == "" {
		al.Cwd, _ = os.Getwd()
	}
	present := false
	if pane := os.Getenv("TMUX_PANE"); pane != "" && os.Getenv("TMUX") != "" {
		al.Session, al.Window, al.Pane, present = tmuxContext(pane)
	}
	result := map[string]string{}
	switch {
	case present && !always:
		result["status"], result["reason"] = "skipped", "someone is using this tmux session"
	case len(agentwatch.ActiveSubscribers(state)) == 0:
		result["status"], result["reason"] = "skipped", "no device subscribed to agent alerts"
	default:
		queued, err := alerts.Queue(state, al)
		if err != nil {
			return err
		}
		result["status"], result["id"] = "queued", queued.ID
	}
	return output(result)
}

// tmuxContext names the pane's session and window, and reports whether an attached client was
// used in the last awayAfter (someone is watching, so the alert is not needed).
func tmuxContext(pane string) (session, window, paneID string, present bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane,
		"#{session_name}\t#{window_index}\t#{pane_id}\t#{session_id}").Output()
	if err != nil {
		return "", "", pane, false
	}
	f := strings.Split(strings.TrimSpace(string(out)), "\t")
	if len(f) < 4 {
		return "", "", pane, false
	}
	session, window, paneID = f[0], f[1], f[2]
	clients, err := exec.CommandContext(ctx, "tmux", "list-clients", "-t", f[3], "-F", "#{client_activity}").Output()
	if err != nil {
		return session, window, paneID, false
	}
	for _, line := range strings.Fields(string(clients)) {
		if at, err := strconv.ParseInt(line, 10, 64); err == nil && time.Since(time.Unix(at, 0)) < awayAfter {
			return session, window, paneID, true
		}
	}
	return session, window, paneID, false
}
