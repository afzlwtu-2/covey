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

func TestLastProfileAndModeRememberedOnStartAndConfig(t *testing.T) {
	m, _ := newTestManager(t)
	if got := m.LastProfile(); got != nil {
		t.Fatalf("expected nil initial LastProfile, got %+v", got)
	}
	m.rememberChoices(CreateRequest{
		Provider: "claude",
		Account:  "ch",
		Model:    "opus",
		Effort:   "high",
		Mode:     "yolo",
	})
	got := m.LastProfile()
	if got == nil || got.Provider != "claude" || got.Account != "ch" || got.Model != "opus" || got.Effort != "high" || got.Mode != "yolo" {
		t.Fatalf("after create: got %+v", got)
	}
	if lc := m.LastChoices()["claude/ch"]; lc.Mode != "yolo" || lc.Model != "opus" || lc.Effort != "high" {
		t.Fatalf("last choice missing mode: %+v", lc)
	}

	// Changing mode or switching sign-ins updates LastProfile and LastChoices.
	planMode := "plan"
	m.rememberConfig(
		Info{Provider: "claude", Account: "ch", Model: "opus", Effort: "high", Mode: "yolo"},
		ConfigRequest{Mode: &planMode},
	)
	got = m.LastProfile()
	if got == nil || got.Mode != "plan" || got.Model != "opus" {
		t.Fatalf("after mode change: got %+v", got)
	}
	if lc := m.LastChoices()["claude/ch"]; lc.Mode != "plan" {
		t.Fatalf("last choice mode not updated: %+v", lc)
	}

	m.rememberConfig(
		Info{Provider: "claude", Account: "ch", Model: "opus", Effort: "high", Mode: "plan"},
		ConfigRequest{Switch: &Target{Provider: "codex", Account: "hrm", Model: "gpt-5.4", Effort: "xhigh"}},
	)
	got = m.LastProfile()
	if got == nil || got.Provider != "codex" || got.Account != "hrm" || got.Model != "gpt-5.4" || got.Effort != "xhigh" || got.Mode != "plan" {
		t.Fatalf("after switch: got %+v", got)
	}
}

func TestProviderModesNeverExposeDefaultLabel(t *testing.T) {
	m, _ := newTestManager(t)
	m.seedKnownModels("qwen", "", KnownModels{
		Models: []Option{{ID: "qwen3-coder", Name: "Qwen3 Coder"}},
		Model:  "qwen3-coder",
		Modes: []Option{
			{ID: "default", Name: "Default permissions"},
			{ID: "yolo", Name: "YOLO"},
		},
	})
	modes := m.providerModes()
	for prov, list := range modes {
		for _, opt := range list {
			if opt.Name == "Default" || opt.Name == "Default permissions" {
				t.Fatalf("provider %s exposed default mode name: %+v", prov, opt)
			}
		}
	}
	foundAsk := false
	for _, opt := range modes["qwen"] {
		if opt.ID == "default" && opt.Name == "Ask" {
			foundAsk = true
		}
	}
	if !foundAsk {
		t.Fatalf("expected qwen default mode normalized to Ask, got %+v", modes["qwen"])
	}
}
