// Tests for the automatic answers to permission prompts in YOLO mode.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	// Variables the command itself sets are followed; others are named without claiming a path.
	for _, c := range []struct{ cmd, want string }{
		{`D=/tmp/guardtest; mkdir -p $D; touch $D/a.test; rm -f $D/*.test`, ""},
		{"J=/home/u/.local/state/agent-jobs/P/N; rm -f $J/*.test", ""},
		{"J=~/jobs\nrm -f \"$J\"/*.test", ""},
		{`J="$HOME/jobs" && rm -rf ${J}/a`, ""},
		{"cd x && J=/a/b && rm -rf $J/c", ""},
		{"export A=/a/b B=c; X=$A/$B; rm -rf $X/usr", ""},
		{"for l in a b\ndo\n d=.claude/worktrees/N\n rm -f $d/$l\ndone", ""},
		{"for d in a b; do rm -rf $d/x; done", ""},
		{"for d in $(ls); do rm -rf $d/x; done", ""},
		{"bash -c 'J=/a/b; rm -rf $J/c'", ""},
		{"rm -rf ${J:?}/x", ""},
		{`rm -rf "${J:?not set}"/*`, ""},
		{"(cd x; J=/a/b; rm -rf $J/c)", ""},

		{"rm -f $J/*.test", "?J"},
		{"J=$(mktemp -d); rm -rf $J/x", "?J"},
		{"J=`mktemp -d`; rm -rf $J/x", "?J"},
		{"cd x && J=/a/b; rm -rf $J/c", "?J"},
		{"J=/a/b cmd; rm -rf $J/c", "?J"},
		{"(J=/a/b); rm -rf $J/c", "?J"},
		{"J=/a/b | cat; rm -rf $J/c", "?J"},
		{"if x; then J=/a/b; fi; rm -rf $J/c", "?J"},
		{"J=/a/b; if x; then J=; else y; fi; rm -rf $J/c", "?J"},
		{"case x in a) J=/a/b;; esac; rm -rf $J/c", "?J"},
		{"J=/a/b; read J; rm -rf $J/c", "?J"},
		{"J=/a/b; eval $x; rm -rf $J/c", "?J"},
		{"echo \"\nJ=/a/b\n\"; rm -rf $J/c", "?J"},
		{"cat <<E\nJ=/a/b\nE\nrm -rf $J/c", "?J"},
		{"J=(/a/b); rm -rf $J/c", "?J"},
		{`for d in "$X"; do rm -rf $d/x; done`, "?d"},
		{"rm -rf ${J}/usr", "?J"},
		{"rm -rf ${J%x}/usr", "?J"},

		{"J=; rm -rf $J/usr", "the top-level folder /usr"},
		{"J=/; rm -rf $J", "the whole filesystem"},
		{"J=/home; rm -rf $J/u", "the home folder"},
		{"J=/usr; rm -rf $J/", "the top-level folder /usr"},
		{"J=/a/b; J=/usr; rm -rf $J", "the top-level folder /usr"},
		{"rm -rf /${J:?}", "the top-level folder /J"},
		{"for d in /a/b /usr; do rm -rf $d; done", "the top-level folder /usr"},
		{"if x; then rm -rf /; fi", "the whole filesystem"},
	} {
		got, unknown := removalRisk(c.cmd, home)
		if unknown != "" {
			got = "?" + unknown
		}
		if (c.want == "") != (got == "") || !strings.HasPrefix(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.cmd, got, c.want)
		}
	}
	if ok, why := AutoPermit("Bash", json.RawMessage(`{"command":"rm -f $J/*.test"}`), home); ok ||
		!strings.HasPrefix(why, "Covey refused") || !strings.Contains(why, "what $J is") || !strings.Contains(why, "${J:?}") || strings.Contains(why, "top-level") {
		t.Fatal(ok, why)
	}
	if ok, why := AutoPermit("exec", json.RawMessage(`{"command":["bash","-lc","J=/a/b; rm -f $J/*.test"]}`), home); !ok {
		t.Fatal(why)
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

func TestARefusalSaysWhoRefused(t *testing.T) {
	for want, a := range map[string]Answer{
		"Covey refused this automatically: x": {Text: "Covey refused this automatically: x", automatic: true},
		"The user declined: too wide":         {Text: "too wide"},
		"The user declined this action.":      {},
	} {
		if got := declinedMessage(a); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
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
