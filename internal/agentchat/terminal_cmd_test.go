// Tests the terminal command for covey agents: new sessions drop the resume part, saved ones fill the ID, logins keep their environment, and paired devices are refused.
package agentchat

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

func TestNewTerminalCommand(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{[]string{"claude", "--resume", "{id}"}, []string{"claude"}},
		{[]string{"codex", "resume", "{id}"}, []string{"codex"}},
		{[]string{"env", "A=1", "agy", "--conversation", "{id}"}, []string{"env", "A=1", "agy"}},
		{[]string{"opencode", "--session={id}", "--x"}, []string{"opencode", "--x"}},
		{[]string{"tool"}, []string{"tool"}},
	} {
		if got := newTerminalCommand(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%v: %v, want %v", c.in, got, c.want)
		}
	}
}

func TestTerminalCommandRoute(t *testing.T) {
	m, _ := newTestManager(t)
	c := &hubCall{t: t, h: m.Handler()}
	if code, _ := c.do("POST", "/terminal-command", "peer1", TerminalRequest{Provider: "claude"}); code != http.StatusForbidden {
		t.Fatalf("from a paired device: %d", code)
	}
	code, out := c.do("POST", "/terminal-command", "", TerminalRequest{Provider: "codex", NativeID: "th-1"})
	if code != 200 || len(out["argv"].([]any)) != 3 || out["argv"].([]any)[2] != "th-1" {
		t.Fatalf("resume: %d %v", code, out)
	}
	if code, out := c.do("POST", "/terminal-command", "", TerminalRequest{Provider: "claude"}); code != 200 || len(out["argv"].([]any)) != 1 {
		t.Fatalf("new: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/terminal-command", "", TerminalRequest{Provider: "nope"}); code != http.StatusBadRequest {
		t.Fatalf("unknown agent: %d", code)
	}
	if code, _ := c.do("POST", "/terminal-command", "", TerminalRequest{Provider: "claude", Account: "ghost"}); code != http.StatusBadRequest {
		t.Fatalf("unknown sign-in: %d", code)
	}
	if _, err := m.TerminalCommandFor(context.Background(), TerminalRequest{Provider: "agy", Account: "x"}); err == nil {
		t.Fatal("agy with an account should point to Use in terminal")
	}
}
