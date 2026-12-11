// Installs the Claude Code hooks and the Codex notify program that report agent status and alerts to Covey, keeping every other setting.
package agentwatch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ClaudeEvents are the Claude Code hooks Covey adds: prompts and tool results mark the agent
// working, Notification marks it waiting (and alerts), Stop marks it done (and alerts), and
// PermissionRequest answers the prompts YOLO still raises when the owner is unattended.
var ClaudeEvents = []string{"UserPromptSubmit", "PostToolUse", "Notification", "Stop", "PermissionRequest"}

// HookResult says what installing one agent's hook did.
type HookResult struct {
	File    string `json:"file,omitempty"`
	Changed bool   `json:"changed,omitempty"`
	Ready   bool   `json:"ready"`
	Missing bool   `json:"missing,omitempty"` // the agent is not installed here
	Error   string `json:"error,omitempty"`
}

// ShellJoin quotes words for a POSIX shell command line.
func ShellJoin(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		if w != "" && strings.IndexFunc(w, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@%+,", r))
		}) < 0 {
			out[i] = w
			continue
		}
		out[i] = "'" + strings.ReplaceAll(w, "'", `'"'"'`) + "'"
	}
	return strings.Join(out, " ")
}

func installed(home, dir, program string) bool {
	if st, err := os.Stat(filepath.Join(home, dir)); err == nil && st.IsDir() {
		return true
	}
	if _, err := exec.LookPath(program); err == nil {
		return true
	}
	_, err := os.Stat(filepath.Join(home, ".local", "bin", program))
	return err == nil
}

// EnsureHooks installs the hooks of every agent found under home; base is the `covey notify`
// command line the hooks run. It is safe to call repeatedly: files change only when a hook is missing.
func EnsureHooks(home string, base []string) map[string]HookResult {
	out := map[string]HookResult{}
	claude := HookResult{File: filepath.Join(home, ".claude", "settings.json")}
	if !installed(home, ".claude", "claude") {
		claude.Missing = true
	} else if changed, err := AddClaudeHooks(claude.File, ShellJoin(append(append([]string{}, base...), "--hook", "claude"))); err != nil {
		claude.Error = err.Error()
	} else {
		claude.Changed, claude.Ready = changed, true
	}
	out["claude"] = claude
	codex := HookResult{File: filepath.Join(home, ".codex", "config.toml")}
	if !installed(home, ".codex", "codex") {
		codex.Missing = true
	} else if changed, err := AddCodexNotify(codex.File, append(append([]string{}, base...), "--codex")); err != nil {
		codex.Error = err.Error()
	} else {
		codex.Changed, codex.Ready = changed, true
	}
	out["codex"] = codex
	return out
}

// AddClaudeHooks adds Covey's hook to each of ClaudeEvents that lacks it, keeping every other
// setting and hook. The original file is kept next to it as settings.json.covey-backup.
func AddClaudeHooks(path, command string) (bool, error) {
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
	for _, event := range ClaudeEvents {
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
		group := map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 10}},
		}
		if event == "PostToolUse" || event == "PermissionRequest" {
			group["matcher"] = "*"
		}
		hooks[event] = append(groups, group)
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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if raw != nil {
		if err := os.WriteFile(path+".covey-backup", raw, 0o600); err != nil {
			return false, err
		}
	}
	return true, writeKeepMode(path, append(out, '\n'))
}

// AddCodexNotify sets Codex's top-level notify program. An existing notify setting that is not
// Covey's is left alone and reported.
func AddCodexNotify(path string, words []string) (bool, error) {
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
	for _, l := range strings.SplitAfter(string(raw), "\n") {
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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if raw != nil {
		if err := os.WriteFile(path+".covey-backup", raw, 0o600); err != nil {
			return false, err
		}
	}
	return true, writeKeepMode(path, append([]byte(line), bytes.TrimLeft(raw, "\n")...))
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
