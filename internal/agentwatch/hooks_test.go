// Tests removing the retired agent-alert hooks from Claude Code and Codex settings.
package agentwatch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoveClaudeAlertHooksKeepsPromptHookAndOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	covey := "'/home/u/.local/bin/covey' notify --hook claude"
	orig := `{"model":"opus","hooks":{
	  "Stop":[{"hooks":[{"type":"command","command":"other-tool"}]},{"hooks":[{"type":"command","command":"` + strings.ReplaceAll(covey, `'`, `'`) + `"}]}],
	  "Notification":[{"hooks":[{"type":"command","command":"` + covey + `"}]}],
	  "PermissionRequest":[{"matcher":"*","hooks":[{"type":"command","command":"` + covey + `"},{"type":"command","command":"mine"}]}],
	  "UserPromptSubmit":[{"hooks":[{"type":"command","command":"` + covey + `"}]}]}}`
	if err := os.WriteFile(path, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	changed, err := RemoveClaudeAlertHooks(path)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	raw, _ := os.ReadFile(path)
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	hooks := got["hooks"].(map[string]any)
	if got["model"] != "opus" || len(hooks["Stop"].([]any)) != 1 || hooks["Notification"] != nil ||
		len(hooks["UserPromptSubmit"].([]any)) != 1 || !strings.Contains(string(raw), `"mine"`) ||
		strings.Count(string(raw), "notify --hook claude") != 1 {
		t.Fatalf("%s", raw)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}
	if backup, _ := os.ReadFile(path + ".covey-backup"); string(backup) != orig {
		t.Fatal("no backup")
	}
	if changed, err := RemoveClaudeAlertHooks(path); err != nil || changed {
		t.Fatal("second removal changed the file", err)
	}
	if changed, err := RemoveClaudeAlertHooks(filepath.Join(t.TempDir(), "none.json")); err != nil || changed {
		t.Fatal("missing file", changed, err)
	}
}

func TestRemoveCodexNotifyOnlyCoveys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("model = \"gpt\"\nnotify = [\"/home/u/.local/bin/covey\", \"notify\", \"--codex\"]\n[mcp]\nx = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := RemoveCodexNotify(path); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "model = \"gpt\"\n[mcp]\nx = 1\n" {
		t.Fatalf("%q", raw)
	}
	own := "notify = [\"/home/u/.local/bin/agent-task-done\", \"--codex\"]\n"
	if err := os.WriteFile(path, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := RemoveCodexNotify(path); err != nil || changed {
		t.Fatal("removed the owner's notify", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != own {
		t.Fatalf("%q", raw)
	}
}
