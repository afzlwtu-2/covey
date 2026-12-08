// `covey notify`: queues "an agent needs you" alerts for paired devices, installs the Claude Code and Codex hooks, and lists received alerts.
package main

import (
	"bytes"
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

	"covey/internal/alerts"
)

const notifyUsage = `notify [--title T] [--body B] [--kind approval|question|done|failed|info] [--source S] [--always]
notify --hook claude            read a Claude Code Notification/Stop hook event from stdin
notify --codex EVENT_JSON       a Codex notify event (Codex passes it as the last argument)
notify --bell                   accepted and ignored (terminal bells are not forwarded)
notify install claude|codex     add the hook to ~/.claude/settings.json or ~/.codex/config.toml
notify receive on|off           show alerts from paired devices on this device (default on)
notify status | inbox | dismiss ID|--all
Alerts from inside tmux are sent only while you are away from that pane: nobody is attached
to its session, or no attached client has been used for 90 s. --always sends regardless.`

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
	present := false
	if pane := os.Getenv("TMUX_PANE"); pane != "" && os.Getenv("TMUX") != "" {
		al.Session, al.Window, al.Pane, present = tmuxContext(pane)
	}
	if present && !always {
		return output(map[string]string{"status": "skipped", "reason": "someone is using this tmux session"})
	}
	queued, err := alerts.Queue(state, al)
	if err != nil {
		if hook {
			// A hook must not get in the agent's way; report and succeed.
			return output(map[string]string{"status": "failed", "error": err.Error()})
		}
		return err
	}
	return output(map[string]string{"status": "queued", "id": queued.ID})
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

// notifyHookCommand is the command line a hook runs: the ~/.local/bin/covey wrapper when it
// exists, otherwise this binary with its state directory.
func notifyHookCommand(state string) []string {
	if home, err := os.UserHomeDir(); err == nil {
		wrapper := filepath.Join(home, ".local", "bin", "covey")
		if st, err := os.Stat(wrapper); err == nil && st.Mode()&0o111 != 0 {
			return []string{wrapper, "notify"}
		}
	}
	// The Covey terminal on Android puts its covey wrapper on PATH.
	if p, err := exec.LookPath("covey"); err == nil {
		return []string{p, "notify"}
	}
	self, _ := os.Executable()
	return []string{self, "--state", state, "notify"}
}

func shellJoin(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = shellWord(w)
	}
	return strings.Join(out, " ")
}

func installNotifyHook(state, agent string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	base := notifyHookCommand(state)
	switch agent {
	case "claude":
		path := filepath.Join(home, ".claude", "settings.json")
		command := shellJoin(append(base, "--hook", "claude"))
		changed, err := addClaudeHooks(path, command)
		if err != nil {
			return err
		}
		return output(map[string]any{"installed": "claude", "file": path, "changed": changed, "command": command})
	case "codex":
		path := filepath.Join(home, ".codex", "config.toml")
		words := append(base, "--codex")
		changed, err := addCodexNotify(path, words)
		if err != nil {
			return err
		}
		return output(map[string]any{"installed": "codex", "file": path, "changed": changed})
	}
	return errors.New("notify install claude|codex")
}

// addClaudeHooks adds the Notification and Stop hooks, keeping every other setting and hook.
// A copy of the original file is kept next to it as settings.json.covey-backup.
func addClaudeHooks(path, command string) (bool, error) {
	raw, err := os.ReadFile(path)
	settings := map[string]any{}
	if err == nil {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return false, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	changed := false
	for _, event := range []string{"Notification", "Stop"} {
		groups, _ := hooks[event].([]any)
		found := false
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			list, _ := gm["hooks"].([]any)
			for _, h := range list {
				if hm, _ := h.(map[string]any); hm != nil {
					if c, _ := hm["command"].(string); strings.Contains(c, "notify --hook claude") {
						found = true
					}
				}
			}
		}
		if found {
			continue
		}
		groups = append(groups, map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 10}},
		})
		hooks[event] = groups
		changed = true
	}
	if !changed {
		return false, nil
	}
	settings["hooks"] = hooks
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}
	if raw != nil {
		if err := os.WriteFile(path+".covey-backup", raw, 0o600); err != nil {
			return false, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, append(out, '\n'), 0o600)
}

// addCodexNotify sets Codex's top-level notify program. An existing notify setting that is not
// Covey's is left alone and reported.
func addCodexNotify(path string, words []string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		b, _ := json.Marshal(w)
		quoted[i] = string(b)
	}
	line := "notify = [" + strings.Join(quoted, ", ") + "]\n"
	lines := strings.SplitAfter(string(raw), "\n")
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			break // top-level keys come before the first table
		}
		if key := strings.TrimSpace(strings.SplitN(t, "=", 2)[0]); key == "notify" {
			if strings.Contains(t, `"notify", "--codex"`) {
				return false, nil
			}
			return false, fmt.Errorf("%s already sets notify; replace it with: %s", path, strings.TrimSpace(line))
		}
	}
	if raw != nil {
		if err := os.WriteFile(path+".covey-backup", raw, 0o600); err != nil {
			return false, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, append([]byte(line), bytes.TrimLeft(raw, "\n")...), 0o600)
}
