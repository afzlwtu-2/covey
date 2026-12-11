// Removes the agent-alert hooks Covey once installed in Claude Code and Codex (status, alerts, permission answers), keeping Claude's prompt hook that names tmux tabs and every other setting.
package agentwatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// removedClaudeEvents are the Claude Code hooks of the retired terminal agent alerts. Covey's
// UserPromptSubmit hook stays: it names the tmux tab after the prompt.
var removedClaudeEvents = []string{"PostToolUse", "Notification", "Stop", "PermissionRequest"}

// coveyClaudeHook reports a hook command Covey installed.
func coveyClaudeHook(command string) bool { return strings.Contains(command, "notify --hook claude") }

// RemoveAlertHooks takes the retired agent-alert hooks out of the Claude Code and Codex settings
// under home. It is safe to call repeatedly: files change only when such a hook is there, and
// the previous file is kept next to it with a .covey-backup suffix.
func RemoveAlertHooks(home string) (changed []string, err error) {
	claude := filepath.Join(home, ".claude", "settings.json")
	if ok, cerr := RemoveClaudeAlertHooks(claude); cerr != nil {
		err = cerr
	} else if ok {
		changed = append(changed, claude)
	}
	codex := filepath.Join(home, ".codex", "config.toml")
	if ok, cerr := RemoveCodexNotify(codex); cerr != nil && err == nil {
		err = cerr
	} else if ok {
		changed = append(changed, codex)
	}
	return changed, err
}

// RemoveClaudeAlertHooks drops Covey's hook from each of removedClaudeEvents, and groups and
// events left empty, keeping every other setting and hook.
func RemoveClaudeAlertHooks(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	settings := map[string]any{}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return false, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		return false, nil
	}
	changed := false
	for _, event := range removedClaudeEvents {
		groups, ok := hooks[event].([]any)
		if !ok {
			continue
		}
		var keep []any
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			list, isList := gm["hooks"].([]any)
			if gm == nil || !isList {
				keep = append(keep, g)
				continue
			}
			var rest []any
			for _, h := range list {
				if hm, _ := h.(map[string]any); hm != nil {
					if c, _ := hm["command"].(string); coveyClaudeHook(c) {
						changed = true
						continue
					}
				}
				rest = append(rest, h)
			}
			if len(rest) == 0 {
				continue
			}
			gm["hooks"] = rest
			keep = append(keep, gm)
		}
		if len(keep) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = keep
		}
	}
	if !changed {
		return false, nil
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	} else {
		settings["hooks"] = hooks
	}
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(path+".covey-backup", raw, 0o600); err != nil {
		return false, err
	}
	return true, writeKeepMode(path, append(out, '\n'))
}

// RemoveCodexNotify drops Codex's top-level notify setting when it is Covey's own
// (`covey notify --codex`); any other notify program is left alone.
func RemoveCodexNotify(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	lines := strings.SplitAfter(string(raw), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			break // top-level keys come before the first table
		}
		if key := strings.TrimSpace(strings.SplitN(t, "=", 2)[0]); key == "notify" {
			if !strings.Contains(t, `"notify", "--codex"`) {
				return false, nil
			}
			out := strings.Join(append(append([]string{}, lines[:i]...), lines[i+1:]...), "")
			if err := os.WriteFile(path+".covey-backup", raw, 0o600); err != nil {
				return false, err
			}
			return true, writeKeepMode(path, []byte(out))
		}
	}
	return false, nil
}

// writeKeepMode replaces a settings file atomically, keeping its permissions (new files are 0600).
func writeKeepMode(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), mode)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}
