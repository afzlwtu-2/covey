package agents

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Sessions an agent keeps outside Covey are listed (minus Covey's own) and continue in a
// thread whose first load writes the agent's history; continuing twice opens the same thread.
func TestExternalSessionsListAndContinue(t *testing.T) {
	state := t.TempDir()
	h := newHarness(t, state)
	code, out := h.do("GET", "/providers/fake/external", nil)
	if code != 200 || out["supported"] != true {
		t.Fatalf("list: %d %v", code, out)
	}
	sessions := out["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("sessions: %v", sessions)
	}
	now, old := sessions[0].(map[string]any), sessions[1].(map[string]any)
	if now["sessionId"] != "ext-now" || now["active"] != true || old["active"] != nil || old["title"] != "Old work" {
		t.Fatalf("sessions: %v", sessions)
	}

	code, out = h.do("POST", "/sessions", map[string]any{"providerId": "fake", "cwd": h.cwd, "resume": "ext-old", "title": "Old work"})
	if code != 200 {
		t.Fatalf("continue: %d %v", code, out)
	}
	id := out["id"].(string)
	s := h.waitSnap(id, "loaded history", func(s snap) bool {
		return idle(s) && find(s.Items, func(it storedItemOut) bool { return it.Markdown == "old answer" }) != nil
	})
	if s.Summary.Title != "Old work" || find(s.Items, func(it storedItemOut) bool { return it.Text == "old prompt" }) == nil {
		t.Fatalf("continued thread: %+v %+v", s.Summary, s.Items)
	}
	if _, again := h.do("POST", "/sessions", map[string]any{"providerId": "fake", "cwd": h.cwd, "resume": "ext-old"}); again["id"] != id {
		t.Fatalf("second continue opened %v, want %s", again["id"], id)
	}
	if _, out = h.do("GET", "/providers/fake/external", nil); len(out["sessions"].([]any)) != 1 {
		t.Fatalf("Covey's own thread is still listed: %v", out["sessions"])
	}
	h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain"})
	s = h.waitSnap(id, "turn", func(s snap) bool {
		return idle(s) && find(s.Items, func(it storedItemOut) bool { return it.Text == "plain" }) != nil
	})
	h.srv.Close()
	h.m.Close()

	// After a restart the next load must not write the history a second time.
	h2 := newHarness(t, state)
	h2.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain again"})
	s = h2.waitSnap(id, "resumed turn", func(s snap) bool {
		return idle(s) && find(s.Items, func(it storedItemOut) bool { return it.Text == "plain again" }) != nil
	})
	answers := 0
	for _, it := range s.Items {
		if it.Markdown == "old answer" {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("history written %d times", answers)
	}
}

// A launch command runs the tool through the user's wrapper; only this device's app sets it.
func TestLaunchCommand(t *testing.T) {
	h := newHarness(t, "")
	_, err := h.m.UpdateSetup(context.Background(), SetupUpdate{Launch: map[string]string{"claude": "/bin/true"}})
	if e, ok := err.(*apiError); !ok || e.code != "launch_local_only" {
		t.Fatalf("a peer set a launch command: %v", err)
	}
	local := WithLocal(context.Background())
	if _, err := h.m.UpdateSetup(local, SetupUpdate{Launch: map[string]string{"claude": "ch launch\n--x"}}); err == nil {
		t.Fatal("multi-line launch command accepted")
	}
	if _, err := h.m.UpdateSetup(local, SetupUpdate{Launch: map[string]string{"claude": " \"$HOME/bin/ch\" launch -- "}}); err != nil {
		t.Fatal(err)
	}
	wrapper := envValue(h.m.launchEnv(), "CLAUDE_CODE_EXECUTABLE")
	b, err := os.ReadFile(wrapper)
	if err != nil || !strings.HasSuffix(string(b), "exec \"$HOME/bin/ch\" launch -- \"$@\"\n") {
		t.Fatalf("wrapper %s: %q %v", wrapper, b, err)
	}
	if st, _ := os.Stat(wrapper); st.Mode().Perm() != 0o700 {
		t.Fatalf("wrapper mode %v", st.Mode())
	}
	if _, err := h.m.UpdateSetup(local, SetupUpdate{Launch: map[string]string{"claude": ""}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(envValue(h.m.launchEnv(), "CLAUDE_CODE_EXECUTABLE"), "/agents/launch/") {
		t.Fatal("cleared launch command still used")
	}
}

func TestParseShellDefinition(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"# Defined in /home/u/.config/fish/functions/claude.fish @ line 1\nfunction claude\n    command aisw workspace check --tool claude\n    or return $status\n    \"$HOME/.local/bin/ch\" launch --if-automatic -- $argv\nend\n",
			"\"/home/u/.local/bin/ch\" launch --if-automatic --"},
		{"claude is aliased to `ch launch --'\n", "ch launch --"},
		{"claude is an alias for ~/bin/wrap claude\n", "/home/u/bin/wrap claude"},
		{"claude is a function\nclaude () \n{ \n    exec ~/bin/proxy-claude \"$@\"\n}\n", "/home/u/bin/proxy-claude"},
		{"claude is /home/u/.local/bin/claude\n", ""},
		{"function claude\n    foo | bar $argv\nend\n", ""},
	} {
		if got := parseShellDefinition(c.in, "/home/u"); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}
