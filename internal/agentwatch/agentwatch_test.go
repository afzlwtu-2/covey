// Tests subscriptions, agent status records, choice parsing and answers typed through a fake tmux.
package agentwatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/alerts"
)

const claudeScreen = `● Bash(rm -rf build)
╭──────────────────────────────────────────────╮
│ Bash command                                 │
│   rm -rf build                               │
│ Do you want to proceed?                      │
│ ❯ 1. Yes                                     │
│   2. Yes, and don't ask again for rm commands │
│   3. No, and tell Claude what to do          │
│      differently (esc)                       │
╰──────────────────────────────────────────────╯`

func TestParseOptions(t *testing.T) {
	prompt, opts := ParseOptions(claudeScreen)
	if prompt != "Do you want to proceed?" || len(opts) != 3 || opts[0] != (alerts.Option{Key: "1", Label: "Yes"}) ||
		opts[2].Label != "No, and tell Claude what to do" {
		t.Fatalf("%q %+v", prompt, opts)
	}
	// A numbered list in ordinary output is not a choice when it does not start at 1.
	if _, opts := ParseOptions("steps:\n 4. build\n 5. test"); opts != nil {
		t.Fatalf("%+v", opts)
	}
	if _, opts := ParseOptions("nothing to choose"); opts != nil {
		t.Fatalf("%+v", opts)
	}
}

func TestSubscriptions(t *testing.T) {
	state := t.TempDir()
	if _, err := SetSubscriber(state, "phone", "Phone", On); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSubscriber(state, "tablet", "Tablet", Paused); err != nil {
		t.Fatal(err)
	}
	if got := ActiveSubscribers(state); len(got) != 1 || got[0] != "phone" {
		t.Fatalf("%v", got)
	}
	if _, err := SetSubscriber(state, "phone", "", "sometimes"); err != ErrState {
		t.Fatal(err)
	}
	if _, err := SetSubscriber(state, "phone", "", Off); err != nil {
		t.Fatal(err)
	}
	if got := Subscribers(state); len(got) != 1 || got["tablet"].Name != "Tablet" {
		t.Fatalf("%v", got)
	}
	if FollowState(state, "laptop") != Off {
		t.Fatal("following a device never subscribed to")
	}
	if st, _ := os.Stat(subscribersPath(state)); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

// fakeTmux installs a tmux that knows pane %3 on any server, prints screen for capture-pane and
// logs every call.
func fakeTmux(t *testing.T, screen string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	if err := os.WriteFile(filepath.Join(dir, "screen"), []byte(screen), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
printf '%s\n' "$*" >> '` + log + `'
case "$*" in
*list-panes*) printf '%%3\n' ;;
*capture-pane*) cat '` + filepath.Join(dir, "screen") + `' ;;
esac
`
	bin := filepath.Join(dir, "tmux")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	old := tmuxBin
	tmuxBin = bin
	t.Cleanup(func() { tmuxBin = old })
	return log
}

func TestStatusListAndAnswer(t *testing.T) {
	state := t.TempDir()
	log := fakeTmux(t, claudeScreen)
	key := Key("/tmp/tmux-1000/default", "%3", "claude", "/w/app")
	if _, err := Record(state, Agent{Key: key, Source: "claude", Status: Waiting, Title: "Claude needs your approval",
		Session: "work", Window: "1", Pane: "%3", Socket: "/tmp/tmux-1000/default", Cwd: "/w/app"}); err != nil {
		t.Fatal(err)
	}
	gone := Key("/tmp/tmux-1000/default", "%9", "claude", "/w/old")
	if _, err := Record(state, Agent{Key: gone, Status: Done, Pane: "%9", Socket: "/tmp/tmux-1000/default"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Record(state, Agent{Source: "codex", Status: Done, Cwd: "/w/lib"}); err != nil {
		t.Fatal(err)
	}
	list := List(state)
	if len(list) != 2 || list[0].Key != key || list[0].Status != Waiting || len(list[0].Options) != 3 ||
		list[0].Socket != "" || !strings.Contains(list[0].Screen, "Do you want to proceed?") || list[1].Source != "codex" {
		t.Fatalf("%+v", list)
	}
	if _, err := os.Stat(agentPath(state, gone)); !os.IsNotExist(err) {
		t.Fatal("closed pane not forgotten")
	}
	al := WithChoices(state, alerts.Alert{Agent: key, Kind: alerts.KindApproval})
	if al.Prompt != "Do you want to proceed?" || len(al.Options) != 3 {
		t.Fatalf("%+v", al)
	}

	if _, err := Apply(state, Answer{Agent: key, Option: "2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(state, Answer{Agent: key, Text: "use make\nclean instead"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(state, Answer{Agent: key, Key: "escape"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Answer{{Agent: key}, {Agent: key, Option: "0"}, {Agent: key, Key: "C-c"}} {
		if _, err := Apply(state, bad); err != ErrAnswer {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	for _, missing := range []string{gone, "../../etc", ""} {
		if _, err := Apply(state, Answer{Agent: missing, Option: "1"}); err != ErrUnknownAgent {
			t.Fatalf("%q: %v", missing, err)
		}
	}
	calls, _ := os.ReadFile(log)
	for _, want := range []string{
		"-S /tmp/tmux-1000/default send-keys -t %3 -l -- 2",
		"send-keys -t %3 -l -- use make clean instead",
		"send-keys -t %3 Enter",
		"send-keys -t %3 Escape",
	} {
		if !strings.Contains(string(calls), want+"\n") {
			t.Fatalf("missing %q in\n%s", want, calls)
		}
	}
	if a, _ := readAgent(state, key); a.Status != Working || a.Session != "work" || a.Options != nil {
		t.Fatalf("%+v", a)
	}
}

func TestRepeatedWorkingIsNotRewritten(t *testing.T) {
	state := t.TempDir()
	first, err := Record(state, Agent{Source: "claude", Status: Working, Cwd: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	path := agentPath(state, first.Key)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if _, err := Record(state, Agent{Source: "claude", Status: Working, Cwd: "/w"}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) || after.Mode() != before.Mode() {
		t.Fatal("rewritten")
	}
}
