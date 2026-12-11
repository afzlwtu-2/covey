// Tests for the automatic answers to permission prompts in YOLO mode.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDangerousRemoval(t *testing.T) {
	home := "/home/u"
	bad := []string{"rm -rf /", "rm -rf ~", "sudo rm -rf $HOME/", "rm -rf ~/*", "rm -rf /usr", "cd x && rm -fr /etc/",
		`rm -rf "$DIR/"`, "rm -rf ${HOME}", "find / -delete", "X=1 rm -r /home", "rm -rf /*"}
	for _, c := range bad {
		if DangerousRemoval(c, home) == "" {
			t.Errorf("%q not refused", c)
		}
	}
	good := []string{"rm -rf /tmp", "rm -rf /tmp/x", "rm -rf build", "rm -rf ~/proj/build", "rm -f .git/index.lock",
		"rm -rf /home/u/@Projects/x/node_modules", "echo rm -rf /", "git rm -r docs", "rm -rf $DIR"}
	for _, c := range good {
		if r := DangerousRemoval(c, home); r != "" {
			t.Errorf("%q refused: %s", c, r)
		}
	}
	if ok, why := AutoPermit("Write", json.RawMessage(`{"file_path":"/home/u/.bashrc"}`), home); !ok || why != "" {
		t.Fatal("protected-file write should be allowed")
	}
	if ok, why := AutoPermit("Bash", json.RawMessage(`{"command":"rm -rf ~"}`), home); ok || why == "" {
		t.Fatal("home removal should be refused")
	}
	if ok, _ := AutoPermit("exec", json.RawMessage(`{"command":["bash","-lc","rm -rf /"]}`), home); ok {
		t.Fatal("codex argv removal should be refused")
	}
}

func TestReadInteractionMode(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	if m := ReadInteractionMode(state, home); m != ModeUnattended {
		t.Fatal(m)
	}
	_ = os.WriteFile(filepath.Join(home, ".agent-mode"), []byte("attended\n"), 0o600)
	if m := ReadInteractionMode(state, home); m != ModeAttended {
		t.Fatal(m)
	}
	_ = os.MkdirAll(filepath.Join(state, "agentchat"), 0o700)
	_ = os.WriteFile(filepath.Join(state, "agentchat", "settings.json"), []byte(`{"interaction":"unattended"}`), 0o600)
	if m := ReadInteractionMode(state, home); m != ModeUnattended {
		t.Fatal(m)
	}
}
