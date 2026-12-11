// `covey notify`: queues "an agent needs you" alerts for paired devices, installs the Claude Code and Codex hooks, and lists received alerts.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/tmuxtabs"
)

const notifyUsage = `notify [--title T] [--body B] [--kind approval|question|done|failed|info] [--source S] [--always]
notify --hook claude            read a Claude Code hook event from stdin (PermissionRequest:
                                approve in unattended YOLO, else ring and alert)
notify --codex EVENT_JSON       a Codex notify event (Codex passes it as the last argument)
notify --bell                   accepted and ignored (terminal bells are not forwarded)
notify install claude|codex     add the hooks by hand (subscribing from a paired device's
                                Agents tab installs them automatically)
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
		case "install":
			if len(a) != 3 {
				return errors.New("notify install claude|codex")
			}
			return installNotifyHook(state, a[2])
		}
	}
	var al alerts.Alert
	always, hook := false, false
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
			hook = true
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil {
				return err
			}
			if handled, err := claudePermissionHook(state, raw); handled {
				return err
			}
			prompt, submitted := alerts.ClaudePrompt(raw)
			if submitted && os.Getenv("TMUX") != "" {
				// The tab shows the real prompt; injected ones (<task-notification>) are skipped.
				tmuxtabs.SetPanePrompt(os.Getenv("TMUX_PANE"), prompt)
			}
			if working, cwd := alerts.ClaudeWorkEvent(raw); working {
				recordWorking(state, "claude", cwd)
				if submitted {
					// Claude adds a UserPromptSubmit hook's output to the conversation: print nothing.
					return nil
				}
				return output(map[string]string{"status": "working"})
			}
			var perr error
			if al, perr = alerts.ParseClaudeHook(raw); errors.Is(perr, alerts.ErrSilent) {
				return output(map[string]string{"status": "ignored"})
			} else if perr != nil {
				return perr
			}
		case "--codex":
			hook = true
			var perr error
			if al, perr = alerts.ParseCodexEvent(val()); errors.Is(perr, alerts.ErrSilent) {
				return output(map[string]string{"status": "ignored"})
			} else if perr != nil {
				return perr
			}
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
	present, socket := false, ""
	if pane := os.Getenv("TMUX_PANE"); pane != "" && os.Getenv("TMUX") != "" {
		al.Session, al.Window, al.Pane, present = tmuxContext(pane)
		socket = agentwatch.SocketFromEnv(os.Getenv("TMUX"))
	}
	if hook {
		al.Agent = agentwatch.Key(socket, al.Pane, al.Source, al.Cwd)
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
			if !hook {
				return err
			}
			// A hook must not get in the agent's way; report and succeed.
			result["status"], result["error"] = "failed", err.Error()
		} else {
			result["status"], result["id"] = "queued", queued.ID
			al.ID = queued.ID
		}
	}
	if hook {
		status := map[string]string{alerts.KindApproval: agentwatch.Waiting, alerts.KindQuestion: agentwatch.Waiting,
			alerts.KindDone: agentwatch.Done, alerts.KindFailed: agentwatch.Failed}[al.Kind]
		if status != "" {
			_, _ = agentwatch.Record(state, agentwatch.Agent{
				Key: al.Agent, Source: al.Source, Status: status, Title: al.Title, Body: alerts.Clip(al.Body, 600, true),
				Host: al.Host, Cwd: al.Cwd, Session: al.Session, Window: al.Window, Pane: al.Pane, Socket: socket,
				AlertID: result["id"],
			})
		}
	}
	return output(result)
}

// recordWorking marks the agent in this pane (or directory) as working. It runs on every tool
// call, so it reads only the environment: no tmux call and no alert.
func recordWorking(state, source, cwd string) {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	pane, socket := "", ""
	if os.Getenv("TMUX") != "" {
		pane, socket = os.Getenv("TMUX_PANE"), agentwatch.SocketFromEnv(os.Getenv("TMUX"))
	}
	host, _ := os.Hostname()
	_, _ = agentwatch.Record(state, agentwatch.Agent{
		Key: agentwatch.Key(socket, pane, source, cwd), Source: source, Status: agentwatch.Working,
		Host: host, Cwd: cwd, Pane: pane, Socket: socket,
	})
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

// notifyHookCommand is the command line a hook runs: the covey wrapper (~/.local/bin/covey, or
// the one on PATH in Covey's Android terminal) when it runs this state directory, otherwise this
// binary with its state directory.
func notifyHookCommand(state string) []string {
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "covey"))
	}
	if p, err := exec.LookPath("covey"); err == nil {
		candidates = append(candidates, p)
	}
	for _, wrapper := range candidates {
		if wrapperRunsState(wrapper, state) {
			return []string{wrapper, "notify"}
		}
	}
	self, _ := os.Executable()
	return []string{self, "--state", state, "notify"}
}

// wrapperRunsState reports whether path is Covey's executable wrapper for this state directory.
func wrapperRunsState(path, state string) bool {
	st, err := os.Stat(path)
	if err != nil || st.Mode()&0o111 == 0 || st.Size() > 64<<10 {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(state)
	if err != nil {
		return false
	}
	text := string(raw)
	// Covey's wrappers (Linux and the Android terminal) quote the state path they run.
	return strings.Contains(text, "# covey-cli-wrapper (managed by Covey)") &&
		(strings.Contains(text, "'"+abs+"'") || strings.Contains(text, `"`+abs+`"`))
}

// installNotifyHook adds the hooks by hand; subscribing from a paired device's Agents tab
// installs them without this.
func installNotifyHook(state, agent string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if agent != "claude" && agent != "codex" {
		return errors.New("notify install claude|codex")
	}
	res := agentwatch.EnsureHooks(home, notifyHookCommand(state))[agent]
	if res.Missing {
		return fmt.Errorf("%s is not installed here", agent)
	}
	if res.Error != "" {
		return errors.New(res.Error)
	}
	return output(map[string]any{"installed": agent, "file": res.File, "changed": res.Changed})
}
