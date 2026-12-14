// Tests the MCP tool schema helper (descriptions holding a colon stay strings) and the rules-link match that keeps the shared rules out of the instructions of agents that already load them.
package main

import (
	"testing"

	"covey/internal/agentchat"
	"covey/internal/hubmigrate"
)

func TestSchemaDescriptionWithColonIsString(t *testing.T) {
	s := schema(map[string]string{
		"url":    "The URL (http, https, file, about:).",
		"folder": "Absolute path (default: this folder).",
		"n":      "integer: A count.",
		"on":     "boolean: Turn it on.",
	})
	props := s["properties"].(map[string]any)
	want := map[string]string{"url": "string", "folder": "string", "n": "integer", "on": "boolean"}
	for name, typ := range want {
		p := props[name].(map[string]any)
		if p["type"] != typ {
			t.Fatalf("%s: type %v, want %s", name, p["type"], typ)
		}
	}
	if d := props["url"].(map[string]any)["description"]; d != "The URL (http, https, file, about:)." {
		t.Fatalf("url description cut: %q", d)
	}
}

func TestEveryToolSchemaUsesValidTypes(t *testing.T) {
	for _, tool := range mcpTools() {
		props, _ := tool.Schema["properties"].(map[string]any)
		for name, p := range props {
			typ, _ := p.(map[string]any)["type"].(string)
			if !jsonSchemaTypes[typ] {
				t.Errorf("%s.%s: invalid type %q", tool.Name, name, typ)
			}
		}
	}
}

func TestRulesLinkedMatchesAgentDisplayNames(t *testing.T) {
	hub := agentchat.Hub{}
	hub.Migration.Links = []hubmigrate.Link{
		{Agent: "Claude Code", State: "ok"},
		{Agent: "Codex (aisw osama)", State: "ok"},
		{Agent: "Qwen Code", State: "missing"},
	}
	for agent, want := range map[string]bool{"claude": true, "codex": true, "qwen": false, "": false} {
		if got := rulesLinked(hub, agent); got != want {
			t.Errorf("rulesLinked(%q) = %v, want %v", agent, got, want)
		}
	}
}
