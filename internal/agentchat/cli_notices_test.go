// Tests CLI notices across stream-json, app-server, ACP and labelled terminal output.
package agentchat

import (
	"context"
	"encoding/json"
	"io"
	"testing"
)

func TestCLINotices(t *testing.T) {
	m := NewManager(t.TempDir(), &Launcher{})
	for _, provider := range []string{"claude", "codex", "agy", "qwen"} {
		t.Run(provider, func(t *testing.T) {
			s := newSession(m, Info{ID: provider, Provider: provider})
			p := Provider{ID: provider}
			switch provider {
			case "claude":
				newClaudeDriver(m, s, p).handle(claudeLine{Type: "system", Subtype: "notification", Text: "Tip: Try /help", Priority: "low"})
			case "codex":
				newCodexDriver(m, s, p).onNotify("warning", json.RawMessage(`{"message":"Tip: Try /help"}`))
			default:
				d := newACPDriver(m, s, p)
				d.sessionID = "ours"
				d.onNotify("session/update", json.RawMessage(`{"sessionId":"other","update":{"sessionUpdate":"offer","text":"other session"}}`))
				d.onNotify("session/update", json.RawMessage(`{"sessionId":"ours","update":{"sessionUpdate":"notification","type":"tip","content":{"type":"text","text":"Try /help"}}}`))
				d.replaying = true
				d.onNotify("session/alert", json.RawMessage(`{"text":"old alert"}`))
			}
			tail := &tailBuffer{max: 4096}
			w := s.cliStderr(tail)
			io.WriteString(w, "\x1b[32mTip: Try /help\x1b[0m\nraw debug output\nOff")
			io.WriteString(w, "er: Extra capacity\nAlert: token=private\n")
			s.cliEvent("session/alert", json.RawMessage(`{"message":"Check usage","url":"https://example.com/usage"}`))
			s.cliEvent("session/notification", json.RawMessage(`{"text":"Read more","url":"file:///private"}`))
			s.cliEvent("window/showMessage", json.RawMessage(`{"type":2,"message":"Approaching rate limit"}`))
			s.cliEvent("window/showMessage", json.RawMessage(`{"type":4,"message":"debug log ignored"}`))
			s.cliEvent("tool_call_update", json.RawMessage(`{"text":"ignore"}`))
			items := s.EventsFocus(context.Background(), 0, 0, false, true).Items
			if len(items) != 5 || items[0].NoticeKind != "tip" || items[0].Text != "Try /help" || items[1].NoticeKind != "offer" || items[2].Text != "Check usage\n\nhttps://example.com/usage" || items[3].Text != "Read more" || items[4].NoticeKind != "warning" || items[4].Text != "Approaching rate limit" {
				t.Fatalf("unexpected notices: %+v", items)
			}
			// Identical notices/warnings do not repeat across turns on session wake/restart.
			s.upsert(Item{ID: "u-turn", Kind: KindUser, Text: "next question"})
			s.cliNotice("warning", "Approaching rate limit", "")
			after := s.EventsFocus(context.Background(), 0, 0, false, true).Items
			if len(after) != 6 {
				t.Fatalf("duplicate warning was added after user turn: %+v", after)
			}
		})
	}
}

func TestCodexProjectDocConfigAndStartupNoticeDedup(t *testing.T) {
	if cfg := codexThreadConfig(32768, 0); cfg == nil || cfg["project_doc_max_bytes"] != minCodexProjectDocMaxBytes {
		t.Fatalf("expected 32768 to be raised to %d, got %+v", minCodexProjectDocMaxBytes, cfg)
	}
	if cfg := codexThreadConfig(65536, 0); cfg != nil {
		t.Fatalf("expected 65536 to stay untouched, got %+v", cfg)
	}
	if cfg := codexThreadConfig(131072, 0); cfg != nil {
		t.Fatalf("expected 131072 to stay untouched, got %+v", cfg)
	}
	m := NewManager(t.TempDir(), &Launcher{})
	if !m.noteStartupNotice("codex:nux:gpt-6.1-sol:msg") {
		t.Fatal("first startup notice should be allowed")
	}
	if m.noteStartupNotice("codex:nux:gpt-6.1-sol:msg") {
		t.Fatal("duplicate startup notice should be suppressed")
	}
}
