// Tests that Covey's tool updates run against the shared install, not a sign-in folder.
package toolupdate

import (
	"path/filepath"
	"strings"
	"testing"
)


// Updates run against the shared install even when new terminals use one of Covey's sign-ins:
// Codex refuses `codex update` with CODEX_HOME at a sign-in folder.
func TestUpdatesIgnoreCoveySigninHomes(t *testing.T) {
	state := t.TempDir()
	signin := filepath.Join(state, "agentchat", "signins", "codex", "gem")
	m := &Manager{State: state, Env: func() []string {
		return []string{"HOME=/home/u", "CODEX_HOME=" + signin, "CODEX_SQLITE_HOME=/home/u/.codex",
			"CLAUDE_SECURESTORAGE_CONFIG_DIR=" + filepath.Join(state, "agentchat", "signins", "claude", "max")}
	}}
	env := strings.Join(m.environ(), "\n")
	if strings.Contains(env, "CODEX_HOME=") && strings.Contains(env, signin) || strings.Contains(env, "CLAUDE_SECURESTORAGE_CONFIG_DIR") {
		t.Fatalf("sign-in homes kept:\n%s", env)
	}
	// The owner's own CODEX_HOME stays.
	m.Env = func() []string { return []string{"CODEX_HOME=/srv/codex"} }
	if env := m.environ(); len(env) != 1 || env[0] != "CODEX_HOME=/srv/codex" {
		t.Fatalf("%v", env)
	}
}
