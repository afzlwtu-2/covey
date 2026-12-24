// Tests for agents that change the model by themselves: the chosen model stays known, the one that answers shows, and picking the chosen one again goes back.
package agentchat

import (
	"context"
	"encoding/json"
	"testing"
)

var switchModels = []Option{
	{ID: "default", Name: "Default (recommended)", Description: "Opus 5.6 · For complex work"},
	{ID: "opus", Name: "Opus 5.6"}, {ID: "sonnet", Name: "Sonnet 5.6"},
	{ID: "claude-sonnet-5", Name: "Sonnet 5"}, {ID: "claude-opus-4-8", Name: "Opus 4.8"},
	{ID: "claude-haiku-4-5-20251001", Name: "Haiku 4.5"}, {ID: "custom", Name: "Custom"},
}

const (
	claudeInitOpus = `{"type":"system","subtype":"init","model":"claude-opus-5-6"}`
	// As Claude Code sent them on 2026-12-24 (2.1.358), texts shortened.
	claudeRefusalSwitch  = `{"type":"system","subtype":"model_refusal_fallback","trigger":"refusal","direction":"retry","scope":"session","original_model":"claude-opus-5-6","fallback_model":"claude-opus-4-8","content":"Switched to Opus 4.8."}`
	claudeOverloadSwitch = `{"type":"system","subtype":"model_fallback","trigger":"overloaded","original_model":"claude-opus-5-6","fallback_model":"claude-haiku-5-5","content":"Switched to Haiku 5.5"}`
)

func claudeReply(id, model string) string {
	return `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"` + id + `","model":"` + model + `","content":[],"usage":{"input_tokens":2,"output_tokens":1}}}`
}

func switchChat(t *testing.T, model string) (*Manager, *Session, func(...string)) {
	t.Helper()
	m := &Manager{State: t.TempDir(), pending: map[*Session]bool{}, sessions: map[string]*Session{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x", Provider: "claude", Model: model, Models: switchModels, Status: StatusWorking})
	m.sessions["x"] = s
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}, closed: make(chan struct{}),
		waiting: map[string]chan claudeControl{}, blocks: map[int]string{}, streamed: map[string]bool{}}
	return m, s, func(lines ...string) {
		t.Helper()
		for _, line := range lines {
			var l claudeLine
			if err := json.Unmarshal([]byte(line), &l); err != nil {
				t.Fatal(err)
			}
			d.handle(l)
		}
	}
}

func TestClaudeSafetySwitchStaysUntilAModelIsPicked(t *testing.T) {
	m, s, feed := switchChat(t, "opus")
	feed(claudeInitOpus, claudeReply("m1", "claude-opus-5-6"))
	if i := s.Info(); i.ModelSwitch != nil || i.ResolvedModel != "claude-opus-5-6" {
		t.Fatalf("no switch yet: %q %+v", i.ResolvedModel, i.ModelSwitch)
	}
	// The next turn's init names the asked model again; the switch must survive it.
	feed(claudeRefusalSwitch, claudeReply("m2", "claude-opus-4-8"), claudeInitOpus, claudeReply("m3", "claude-opus-4-8"))
	i := s.Info()
	if sw := i.ModelSwitch; sw == nil || sw.Turn || sw.From != "claude-opus-5-6" || sw.To != "claude-opus-4-8" || sw.Why == "" {
		t.Fatalf("switch: %+v", i.ModelSwitch)
	}
	if i.Model != "opus" || i.ResolvedModel != "claude-opus-4-8" || i.startModel() != "claude-opus-4-8" {
		t.Fatalf("model %q, answers %q, starts with %q", i.Model, i.ResolvedModel, i.startModel())
	}
	if !findText(s.Events(context.Background(), 0, 0).Items, KindNotice, "Switched to Opus 4.8") {
		t.Fatal("no notice in the chat")
	}
	opus := "opus"
	i, err := m.Configure("x", ConfigRequest{Model: &opus})
	if err != nil {
		t.Fatal(err)
	}
	if i.ModelSwitch != nil || i.ResolvedModel != "claude-opus-5-6" || i.startModel() != "opus" {
		t.Fatalf("picking Opus 5.6 again: answers %q, starts with %q, %+v", i.ResolvedModel, i.startModel(), i.ModelSwitch)
	}
}

func TestClaudeOverloadSwitchIsForOneTurn(t *testing.T) {
	_, s, feed := switchChat(t, "opus")
	feed(claudeInitOpus, claudeOverloadSwitch, claudeReply("m1", "claude-haiku-5-5"))
	i := s.Info()
	if i.ModelSwitch == nil || !i.ModelSwitch.Turn || i.ResolvedModel != "claude-haiku-5-5" || i.startModel() != "opus" {
		t.Fatalf("overload: %q %+v", i.ResolvedModel, i.ModelSwitch)
	}
	feed(claudeInitOpus, claudeReply("m2", "claude-opus-5-6"))
	if i := s.Info(); i.ModelSwitch != nil || i.ResolvedModel != "claude-opus-5-6" {
		t.Fatalf("next turn: %q %+v", i.ResolvedModel, i.ModelSwitch)
	}
}

func TestClaudeSwitchWithoutAWordAndSideQuestions(t *testing.T) {
	_, s, feed := switchChat(t, "default")
	feed(claudeInitOpus, claudeReply("m1", "claude-opus-4-8"))
	if sw := s.Info().ModelSwitch; sw == nil || sw.From != "claude-opus-5-6" || sw.To != "claude-opus-4-8" {
		t.Fatalf("an unannounced switch: %+v", sw)
	}
	_, s, feed = switchChat(t, "opus")
	feed(claudeInitOpus, `{"type":"system","subtype":"model_refusal_fallback","scope":"local","original_model":"claude-opus-5-6","fallback_model":"claude-opus-4-8","content":"x"}`)
	if i := s.Info(); i.ModelSwitch != nil || i.ResolvedModel != "claude-opus-5-6" {
		t.Fatalf("a side question's fallback changed the chat: %q %+v", i.ResolvedModel, i.ModelSwitch)
	}
}

func TestClaudeModelIs(t *testing.T) {
	for _, c := range []struct {
		chosen, exact string
		same, known   bool
	}{
		{"opus", "claude-opus-5-6", true, true},
		{"opus", "claude-opus-5-6[1m]", true, true},
		{"default", "claude-opus-5-6", true, true},
		{"opus", "claude-opus-4-8", false, true},
		{"opus", "claude-sonnet-5-6", false, true},
		{"claude-sonnet-5", "claude-sonnet-5", true, true},
		{"claude-sonnet-5", "claude-sonnet-5-6", false, true},
		{"claude-sonnet-5", "claude-sonnet-5-20270101", true, true},
		{"claude-haiku-4-5-20251001", "claude-haiku-4-5-20251001", true, true},
		{"claude-haiku-4-5-20251001", "claude-haiku-4-5", true, true},
		{"custom", "claude-opus-5-6", false, false},
		{"", "claude-opus-5-6", false, false},
		{"opus", "", false, false},
	} {
		if same, known := claudeModelIs(switchModels, c.chosen, c.exact); same != c.same || known != c.known {
			t.Errorf("%q answered by %q: same %v known %v", c.chosen, c.exact, same, known)
		}
	}
}

func TestACPAgentChangesItsModel(t *testing.T) {
	models := []Option{{ID: "a", Name: "Model A"}, {ID: "b", Name: "Model B"}}
	i := Info{Model: "b", Models: models}
	if n := i.acpModel("a", "a"); n != "The agent changed the model from Model A to Model B" || i.ModelSwitch == nil || i.ModelSwitch.To != "b" {
		t.Fatalf("%q %+v", n, i.ModelSwitch)
	}
	i.Model = "a" // and back to what Covey asked for
	if n := i.acpModel("b", "a"); n != "" || i.ModelSwitch != nil {
		t.Fatalf("%q %+v", n, i.ModelSwitch)
	}
	i.Model = "b" // the owner's own pick, reported before the reply
	if n := i.acpModel("a", "b"); n != "" || i.ModelSwitch != nil {
		t.Fatalf("%q %+v", n, i.ModelSwitch)
	}
}
