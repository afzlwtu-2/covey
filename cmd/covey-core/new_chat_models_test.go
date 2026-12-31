// Tests that a chat started from the terminal takes a model its own profile offers.
package main

import (
	"testing"

	"covey/internal/agentchat"
)

func TestNewChatTakesAModelTheProfileOffers(t *testing.T) {
	list := func(ids ...string) agentchat.KnownModels {
		var k agentchat.KnownModels
		for _, id := range ids {
			k.Models = append(k.Models, agentchat.Option{ID: id})
		}
		return k
	}
	ov := aiOverview{KnownModels: map[string]agentchat.KnownModels{"codex": list("free"), "codex/plus": list("best", "free"), "claude/a": list("opus")},
		LastChoices: map[string]agentchat.LastChoice{"codex": {Model: "older"}, "claude/a": {Model: "claude-opus-4-8"}}}
	for account, want := range map[string]string{"plus": "best", "unknown": "older"} {
		if got := newChatRequest(ov, "codex", account, "/p").Model; got != want {
			t.Errorf("codex/%s: %q, want %q", account, got, want)
		}
	}
	ov.LastChoices["codex/plus"] = agentchat.LastChoice{Model: "free"}
	if got := newChatRequest(ov, "codex", "plus", "/p").Model; got != "free" {
		t.Errorf("its own last model: %q", got)
	}
	if got := newChatRequest(ov, "claude", "a", "/p").Model; got != "claude-opus-4-8" {
		t.Errorf("a full Claude model name: %q", got)
	}
}
