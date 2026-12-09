// Tests the Claude Code and Codex hook installers.
package agentwatch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddClaudeHooksKeepsSettingsAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	orig := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"other-tool"}]}]}}`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := AddClaudeHooks(path, "'/home/u/.local/bin/covey' notify --hook claude")
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	var got map[string]any
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	hooks := got["hooks"].(map[string]any)
	if got["model"] != "opus" || len(hooks["Stop"].([]any)) != 2 || len(hooks["Notification"].([]any)) != 1 ||
		len(hooks["UserPromptSubmit"].([]any)) != 1 || hooks["PostToolUse"].([]any)[0].(map[string]any)["matcher"] != "*" {
		t.Fatalf("%s", raw)
	}
	if backup, _ := os.ReadFile(path + ".covey-backup"); string(backup) != orig {
		t.Fatal("no backup")
	}
	if changed, err := AddClaudeHooks(path, "covey notify --hook claude"); err != nil || changed {
		t.Fatal("second install changed the file", err)
	}
}

func TestAddCodexNotify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("model = \"gpt\"\n\n[profiles.x]\nnotify = \"ignored\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := AddCodexNotify(path, []string{"/bin/covey", "notify", "--codex"})
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), `notify = ["/bin/covey", "notify", "--codex"]`+"\nmodel") {
		t.Fatalf("%s", raw)
	}
	if changed, err := AddCodexNotify(path, []string{"/bin/covey", "notify", "--codex"}); err != nil || changed {
		t.Fatal("repeat", changed, err)
	}
	other := filepath.Join(t.TempDir(), "config.toml")
	_ = os.WriteFile(other, []byte("notify = [\"mine\"]\n"), 0o600)
	if _, err := AddCodexNotify(other, []string{"covey", "notify", "--codex"}); err == nil {
		t.Fatal("replaced someone else's notify")
	}
}

func TestEnsureHooksSkipsAgentsThatAreNotInstalled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := EnsureHooks(home, []string{"/state dir/bin/covey-core", "--state", "/s", "notify"})
	if !got["claude"].Ready || !got["claude"].Changed || !got["codex"].Missing {
		t.Fatalf("%+v", got)
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if !strings.Contains(string(raw), `"'/state dir/bin/covey-core' --state /s notify --hook claude"`) {
		t.Fatalf("%s", raw)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
		t.Fatal("created ~/.codex for an agent that is not installed")
	}
	if again := EnsureHooks(home, []string{"covey", "notify"}); again["claude"].Changed {
		t.Fatalf("%+v", again)
	}
}
