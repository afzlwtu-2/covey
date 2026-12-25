// Tests `covey hub lint` on a fixture hub: budgets, broken local paths (remote ones skipped), unknown Covey MCP tool names, unlinked guides and a rule repeated in the memories.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHubLint(t *testing.T) {
	home := t.TempDir()
	hub := filepath.Join(home, ".afzl-covey")
	_ = os.MkdirAll(filepath.Join(hub, "memories"), 0o700)
	_ = os.MkdirAll(filepath.Join(hub, "guides"), 0o700)
	_ = os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o700)
	write := func(rel, text string) {
		if err := os.WriteFile(filepath.Join(hub, rel), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md", "# Rules\n\nCall Covey MCP `session_start` first, then `session_begin` and `covey_unknown`.\n"+
		"Data is free only on office Wi-Fi and everything else counts as metered data for agents.\n"+
		"Read `~/.afzl-covey/guides/used.md` and `~/.local/bin` and `~/missing/tool`.\n"+
		"On the dubai server the file `~/@Docker/x.yml` holds it.\n"+strings.Repeat("x", 8200))
	write("memories/MEMORIES.md", "- 2026-12-11: Data is free only on office Wi-Fi and everything else counts as metered data.\n")
	write("guides/used.md", "# Used\n")
	write("guides/orphan.md", "# Orphan\n")
	issues := hubLint(hub, home, map[string]bool{"session_start": true})
	got := map[string][]string{}
	for _, i := range issues {
		got[i.Kind] = append(got[i.Kind], i.File+" "+i.Detail)
	}
	want := map[string]string{
		"over_budget":    "AGENTS.md",
		"broken_path":    "~/missing/tool",
		"unlinked_guide": "guides/orphan.md",
		"duplicate":      "memories/MEMORIES.md",
	}
	for kind, frag := range want {
		if len(got[kind]) != 1 || !strings.Contains(got[kind][0], frag) {
			t.Errorf("%s: %v (want one with %q)", kind, got[kind], frag)
		}
	}
	unknowns := strings.Join(got["unknown_tool"], "\n")
	if len(got["unknown_tool"]) != 2 || !strings.Contains(unknowns, "session_begin") || !strings.Contains(unknowns, "covey_unknown") {
		t.Errorf("unknown_tool: %v", got["unknown_tool"])
	}
}

func TestInstructionsNameRealTools(t *testing.T) {
	tools := mcpToolNames()
	for _, w := range reWord.FindAllString(strings.ReplaceAll(mcpInstructions, "_", "zz"), -1) {
		name := strings.ReplaceAll(w, "zz", "_")
		if !strings.Contains(name, "_") || strings.HasSuffix(name, "_") {
			continue
		}
		if !tools[name] {
			t.Errorf("server instructions name unknown tool %s", name)
		}
	}
}
