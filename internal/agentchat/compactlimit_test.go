// Tests the owner's auto-compact size: profile default and chat override, what Claude Code and Codex are given, and Covey's own check between turns.
package agentchat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompactLimitChatOverridesProfile(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "c1", Provider: "claude", Status: StatusSleeping, Usage: &Usage{ContextUsed: 90_000, ContextSize: 1_000_000}})
	m.registerChat(s)
	if at := s.Info().Usage.ContextCompactAt; at != 0 && at != 400_000 {
		t.Fatalf("agent's own point: %d", at)
	}
	h := m.Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, Prefix+"/compact-limit", strings.NewReader(`{"provider":"claude","tokens":200000}`)))
	var pc ProfileCompact
	if _ = json.Unmarshal(w.Body.Bytes(), &pc); w.Code != http.StatusOK || pc.Profile != "Default" || pc.Tokens != 200_000 {
		t.Fatalf("profile: %d %s", w.Code, w.Body)
	}
	if i := s.Info(); i.CompactLimit != 200_000 || i.Usage.ContextCompactAt != 200_000 {
		t.Fatalf("open chat did not follow its profile: limit %d, gauge %d", i.CompactLimit, i.Usage.ContextCompactAt)
	}
	set := func(v int64) Info {
		t.Helper()
		i, err := m.Configure("c1", ConfigRequest{CompactTokens: &v})
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	if i := set(120_000); i.CompactLimit != 120_000 || i.Usage.ContextCompactAt != 120_000 {
		t.Fatalf("chat override: %+v", i.Usage)
	}
	if i := set(compactAgentsOwn); i.CompactLimit != 0 || i.Usage.ContextCompactAt != 400_000 {
		t.Fatalf("agent's own: limit %d gauge %d", i.CompactLimit, i.Usage.ContextCompactAt)
	}
	if i := set(0); i.CompactLimit != 200_000 {
		t.Fatalf("back to the profile: %d", i.CompactLimit)
	}
	for _, bad := range []int64{5, -7, minCompactTokens - 1} {
		if _, err := m.Configure("c1", ConfigRequest{CompactTokens: &bad}); err == nil {
			t.Errorf("accepted %d", bad)
		}
	}
	// A borrowed seat has a new local name each time; its profile's size still applies.
	if err := m.setSeat("claude", "borrower-1", seatMeta{Account: "gymfi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetProfileCompact("claude", "gymfi", 300_000); err != nil {
		t.Fatal(err)
	}
	if n := m.compactLimitOf(Info{Provider: "claude", Account: "borrower-1"}); n != 300_000 {
		t.Fatalf("seat of gymfi: %d", n)
	}
	if n := m.compactLimitOf(Info{Provider: "codex", Account: "gymfi"}); n != 0 {
		t.Fatalf("another agent's profile: %d", n)
	}
}

func TestCompactLimitReachesTheAgents(t *testing.T) {
	_, s, d, in := queueTestChat(t)
	s.update(func(i *Info) { i.CompactLimit = 187_000; i.Usage = &Usage{ContextSize: 1_000_000} })
	done := make(chan bool, 1)
	go func() { done <- d.setCompactLimit(context.Background(), 187_000) }()
	waitUntil(t, func() bool { return strings.Contains(in.String(), "apply_flag_settings") })
	if !strings.Contains(in.String(), `"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"220000"`) {
		t.Fatalf("Claude Code got %q", in.String())
	}
	feedClaude(t, d, `{"type":"control_response","response":{"subtype":"success","request_id":"covey-1"}}`)
	waitUntil(t, func() bool { return strings.Contains(in.String(), "get_context_usage") })
	// What Claude Code 2.1.358 answers with that window on a 1M-token model.
	feedClaude(t, d, `{"type":"control_response","response":{"subtype":"success","request_id":"covey-2","response":{"maxTokens":220000,"autoCompactThreshold":187000,"isAutoCompactEnabled":true}}}`)
	if !<-done {
		t.Fatal("not applied")
	}
	if u := s.Info().Usage; u.ContextSize != 1_000_000 || u.ContextCompactAt != 187_000 {
		t.Fatalf("gauge %+v", u)
	}
	if w := claudeCompactWindow(0); w != "" {
		t.Fatalf("clearing sends %q", w)
	}
	if cfg := codexThreadConfig(0, 150_000); cfg["model_auto_compact_token_limit"] != int64(150_000) {
		t.Fatalf("Codex got %v", cfg)
	}
}

func TestCoveyCompactsAtTheLimitBetweenTurns(t *testing.T) {
	m, s, _, in := queueTestChat(t)
	s.update(func(i *Info) {
		i.Commands = []Command{{Name: "compress"}} // Qwen Code's name for it
		i.CompactLimit = 100_000
		i.Usage = &Usage{ContextUsed: 99_000, ContextSize: 1_000_000}
	})
	if why := m.compactDue(s); why != "" {
		t.Fatalf("too early: %s", why)
	}
	s.update(func(i *Info) { i.Usage.ContextUsed = 101_000 })
	m.turnDone(s, "")
	waitUntil(t, func() bool { return strings.Contains(in.String(), "/compress") })
	// The compaction left more than the limit: no compaction before every message.
	s.update(func(i *Info) { i.Usage.ContextUsed = 104_000 })
	if why := m.compactDue(s); why != "" {
		t.Fatalf("compacts again at once: %s", why)
	}
	s.update(func(i *Info) { i.Usage.ContextUsed = 116_000 })
	if m.compactDue(s) == "" {
		t.Fatal("never compacts again")
	}
	// A later, smaller reading counts as what the compaction left.
	s.update(func(i *Info) { i.Usage.ContextUsed = 30_000 })
	m.compactDue(s)
	s.update(func(i *Info) { i.Usage.ContextUsed = 100_500 })
	if m.compactDue(s) == "" {
		t.Fatal("stale reading blocks the limit")
	}
}
