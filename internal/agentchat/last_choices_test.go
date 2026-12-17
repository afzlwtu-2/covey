// Tests that the model and effort last picked for each sign-in are remembered and offered to the next new chat.
package agentchat

import "testing"

func TestLastChoicesAreRememberedPerSignin(t *testing.T) {
	m, _ := newTestManager(t)
	m.rememberChoices(CreateRequest{Provider: "claude", Account: "ch", Model: "opus", Effort: "high"})
	m.rememberChoices(CreateRequest{Plan: &Plan{
		Targets:  []Target{{Provider: "codex", Account: "hrm", Model: "gpt-5", Effort: "xhigh"}, {Provider: "claude", Account: "ch", Model: "sonnet"}},
		Fallback: &Target{Provider: "codex", Model: "gpt-5-mini"},
	}})
	m.rememberChoices(CreateRequest{Provider: "claude", Account: "other"}) // no model: nothing stored
	got := m.LastChoices()
	want := map[string]LastChoice{
		"claude/ch": {Model: "sonnet"}, // the newest pick wins, effort included
		"codex/hrm": {Model: "gpt-5", Effort: "xhigh"},
		"codex":     {Model: "gpt-5-mini"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s: got %+v want %+v", k, got[k], v)
		}
	}
}
