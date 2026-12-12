// Tests the terminal command for covey agents: new sessions drop the resume part, saved ones fill the ID, logins keep their environment, and paired devices are refused.
package agentchat

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// A session that starts with "continue" is titled by the next real prompt; one with only
// filler keeps it.
func TestTranscriptTitleSkipsFiller(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, prompts ...string) string {
		var b []byte
		for _, p := range prompts {
			line, _ := json.Marshal(map[string]any{"type": "user", "cwd": "/w", "message": map[string]any{"content": p}})
			b = append(append(b, line...), '\n')
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if title, cwd := claudeTranscriptHead(write("a.jsonl", "Continue.", "Fix the relay reconnect")); title != "Fix the relay reconnect" || cwd != "/w" {
		t.Fatalf("after filler: %q %q", title, cwd)
	}
	if title, _ := claudeTranscriptHead(write("b.jsonl", "continue", "yes")); title != "continue" {
		t.Fatalf("only filler: %q", title)
	}
	if title, _ := claudeTranscriptHead(write("c.jsonl", "continue the release and then check")); title != "continue the release and then check" {
		t.Fatalf("a real prompt that starts with continue: %q", title)
	}
	// Claude's own title (aiTitle) names the session; a rename (customTitle) wins over it.
	p := write("d.jsonl", "continue")
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"type":"ai-title","aiTitle":"Missing items from the last session"}` + "\n")
	_ = f.Close()
	if title, _ := claudeTranscriptHead(p); title != "Missing items from the last session" {
		t.Fatalf("ai title: %q", title)
	}
	// In a long transcript the latest title and a rename sit at the end, past the head scan.
	f, _ = os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	pad := `{"type":"assistant","message":{"content":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
	for range 700 {
		_, _ = f.WriteString(pad)
	}
	_, _ = f.WriteString(`{"type":"ai-title","aiTitle":"Later AI title"}` + "\n")
	_ = f.Close()
	if title, _ := claudeTranscriptHead(p); title != "Later AI title" {
		t.Fatalf("latest AI title: %q", title)
	}
	f, _ = os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"type":"custom-title","customTitle":"Agent Hub phase 2"}` + "\n" + `{"type":"ai-title","aiTitle":"Even later AI title"}` + "\n")
	_ = f.Close()
	if title, _ := claudeTranscriptHead(p); title != "Agent Hub phase 2" {
		t.Fatalf("renamed: %q", title)
	}
}
