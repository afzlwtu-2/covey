// Tests for chat token usage: Claude's cache reads and writes, its context window and cost across restarts, and Codex's cached input.
package agentchat

import (
	"encoding/json"
	"testing"
)

// Lines as Claude Code 2.1.345 printed them for two turns (haiku, "reply ok").
const (
	claudeTurn1Assistant = `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","model":"claude-haiku-5-5","content":[],"usage":{"input_tokens":2,"cache_creation_input_tokens":3292,"cache_read_input_tokens":0,"output_tokens":4}}}`
	claudeTurn1Result    = `{"type":"result","subtype":"success","total_cost_usd":0.0004137,"usage":{"input_tokens":2,"cache_creation_input_tokens":3292,"cache_read_input_tokens":0,"output_tokens":4},"modelUsage":{"claude-haiku-5-5":{"inputTokens":2,"outputTokens":4,"cacheReadInputTokens":0,"cacheCreationInputTokens":3292,"contextWindow":1000000}}}`
	claudeTurn2Assistant = `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m2","model":"claude-haiku-5-5","content":[],"usage":{"input_tokens":4,"cache_creation_input_tokens":351,"cache_read_input_tokens":2955,"output_tokens":3}}}`
	claudeTurn2Result    = `{"type":"result","subtype":"success","total_cost_usd":0.000489525,"usage":{"input_tokens":4,"cache_creation_input_tokens":351,"cache_read_input_tokens":2955,"output_tokens":4},"modelUsage":{"claude-haiku-5-5":{"inputTokens":6,"outputTokens":8,"cacheReadInputTokens":2955,"cacheCreationInputTokens":3643,"contextWindow":1000000},"claude-sub":{"contextWindow":200000}}}`
	// A subagent's request does not change the main conversation's context.
	claudeSubAssistant = `{"type":"assistant","parent_tool_use_id":"tool-1","message":{"id":"s1","model":"claude-sub","content":[],"usage":{"input_tokens":90000,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":5}}}`
)

func TestClaudeUsageCountsCacheContextAndCost(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	// The chat already cost $1 in an earlier Claude process; this one starts counting at 0.
	s := newSession(m, Info{ID: "x", Model: "default", Usage: &Usage{CostUSD: 1}})
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}, closed: make(chan struct{}),
		waiting: map[string]chan claudeControl{}, blocks: map[int]string{}, streamed: map[string]bool{}, costBase: 1}
	feed := func(line string) {
		t.Helper()
		var l claudeLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		d.handle(l)
	}
	feed(claudeTurn1Assistant)
	if u := s.Info().Usage; u.ContextUsed != 2+3292+4 {
		t.Fatalf("context after the first reply: %+v", u)
	}
	feed(claudeTurn1Result)
	feed(claudeTurn2Assistant)
	feed(claudeSubAssistant)
	feed(claudeTurn2Result)
	if info := s.Info(); info.Model != "default" || info.ResolvedModel != "claude-haiku-5-5" {
		t.Fatalf("Claude model selection %q, resolved model %q", info.Model, info.ResolvedModel)
	}
	u := s.Info().Usage
	// Every request counts, the subagent's too; the larger of streamed and final output wins.
	want := Usage{
		InputTokens: 2 + 3292 + 4 + 351 + 2955 + 90000, OutputTokens: 4 + max(3+5, 4),
		CacheReadTokens: 2955, CacheWriteTokens: 3292 + 351,
		ContextUsed: 4 + 351 + 2955 + 3, ContextSize: 1000000, CostUSD: 1 + 0.000489525,
	}
	if *u != want {
		t.Fatalf("usage\n got %+v\nwant %+v", *u, want)
	}
}

func TestCodexUsageKeepsCachedInput(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x"})
	d := &codexDriver{m: m, s: s, p: Provider{ID: "codex"}}
	d.onNotify("thread/tokenUsage/updated", json.RawMessage(`{"tokenUsage":{"total":{"inputTokens":12000,"cachedInputTokens":9000,"cacheWriteInputTokens":0,"outputTokens":300,"totalTokens":12300},"last":{"totalTokens":5000},"modelContextWindow":272000}}`))
	u := s.Info().Usage
	if u == nil || u.InputTokens != 12000 || u.CacheReadTokens != 9000 || u.OutputTokens != 300 || u.ContextUsed != 5000 || u.ContextSize != 272000 {
		t.Fatalf("usage %+v", u)
	}
}
