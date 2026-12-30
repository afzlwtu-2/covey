//go:build !slim || agents

// What `covey mcp` tells an agent that knows nothing about Covey: the shared rules (AGENTS.md) in its instructions unless its own rules file already links them, the Agent Hub's Markdown as MCP resources, and agent_rules for a project's rules files, so a newly installed terminal agent has the same knowledge as one Covey runs.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"covey/internal/agentchat"
)

// mcpRulesMax caps the shared rules quoted in the instructions.
const mcpRulesMax = 48 << 10

// clientAgent maps an MCP client's name to the agent id the hub links rules for.
func clientAgent(name string) string {
	n := strings.ToLower(name)
	for _, k := range []struct{ match, agent string }{
		{"claude", "claude"}, {"codex", "codex"}, {"qwen", "qwen"}, {"gemini", "gemini"},
		{"antigravity", "agy"}, {"agy", "agy"}, {"opencode", "opencode"}, {"cursor", "cursor"},
	} {
		if strings.Contains(n, k.match) {
			return k.agent
		}
	}
	return ""
}

// hubOverview reads the hub through the agent; without one it falls back to ~/.afzl-covey.
func (e *mcpEnv) hubOverview(ctx context.Context) (agentchat.Hub, bool) {
	var hub agentchat.Hub
	if e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub", nil, &hub) == nil {
		return hub, true
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".afzl-covey")
	hub.Home = home
	add := func(list *[]agentchat.HubFile, pattern string) {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		sort.Strings(matches)
		for _, p := range matches {
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				*list = append(*list, agentchat.HubFile{Name: filepath.Base(p), Path: p, Size: st.Size(), Updated: st.ModTime().UnixMilli()})
			}
		}
	}
	add(&hub.Rules, "AGENTS.md")
	add(&hub.Memories, "memories/*.md")
	add(&hub.Guides, "guides/*.md")
	return hub, false
}

// hubText reads a hub file through the agent (which checks it is in the hub), or directly
// when the agent is not running and the file is one the fallback listed.
func (e *mcpEnv) hubText(ctx context.Context, path string) (string, error) {
	var f map[string]any
	err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/file?path="+url.QueryEscape(path), nil, &f)
	if err == nil {
		t, _ := f["text"].(string)
		return t, nil
	}
	hub, live := e.hubOverview(ctx)
	if live {
		return "", err
	}
	for _, list := range [][]agentchat.HubFile{hub.Rules, hub.Memories, hub.Guides} {
		for _, x := range list {
			if x.Path == path {
				b, rerr := os.ReadFile(path)
				return string(b), rerr
			}
		}
	}
	return "", errors.New("not a hub file")
}

// rulesLinked reports whether agent's own rules file already brings in the hub's AGENTS.md.
func rulesLinked(hub agentchat.Hub, agent string) bool {
	if agent == "" {
		return false
	}
	for _, l := range hub.Migration.Links {
		// Links name the agent for people ("Claude Code", "Codex (aisw osama)").
		if clientAgent(l.Agent) == agent && l.State == "ok" {
			return true
		}
	}
	return false
}

// instructionsFor builds the server instructions for the client that connected.
func (e *mcpEnv) instructionsFor(client string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var b strings.Builder
	b.WriteString(mcpInstructions)
	hub, _ := e.hubOverview(ctx)
	if len(hub.Rules) == 0 {
		return b.String()
	}
	rules := hub.Rules[0].Path
	agent := clientAgent(client)
	if agent == "" {
		agent = ancestorAgent(os.Getpid())
	}
	if agent == "agy" || agent == "gemini" {
		// These agents tend to run long chains of tools without a word, so the owner (in a
		// Covey chat or the terminal) sees only commands.
		b.WriteString("\n\nKeep the owner informed like other coding agents do: before each batch of tool calls, write one short plain sentence of visible text saying what you are about to do and why, and end each turn with a short summary of what changed. Thoughts are not shown to the owner as messages.")
	}
	if rulesLinked(hub, agent) {
		fmt.Fprintf(&b, "\n\nThe owner's shared agent rules (%s) are already part of your instructions through your own rules file. agent_rules shows them with a project's rules; the hub_* tools and the resources list the memories and guides.", rules)
		return b.String()
	}
	text, err := e.hubText(ctx, rules)
	if err != nil || strings.TrimSpace(text) == "" {
		fmt.Fprintf(&b, "\n\nRead the owner's shared agent rules before acting: call agent_rules (or read %s).", rules)
		return b.String()
	}
	if len(text) > mcpRulesMax {
		text = text[:mcpRulesMax] + "\n…(cut; agent_rules returns all of it)"
	}
	fmt.Fprintf(&b, "\n\nYour own rules file does not include the owner's shared agent rules, so here they are. Follow them like your own instructions (they bind every agent on the owner's devices). Paths starting with ~/.afzl-covey are the Agent Hub: read them with hub_read or as MCP resources. Call agent_rules with your working folder for the project's own AGENTS.md/CLAUDE.md as well.\n\n<shared-rules path=%q>\n%s\n</shared-rules>", rules, strings.TrimSpace(text))
	return b.String()
}

// --- resources ---

func hubResourceURI(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

func (e *mcpEnv) resources(ctx context.Context) []map[string]any {
	hub, _ := e.hubOverview(ctx)
	var out []map[string]any
	add := func(kind string, files []agentchat.HubFile) {
		for _, f := range files {
			out = append(out, map[string]any{"uri": hubResourceURI(f.Path), "name": f.Name, "title": kind + ": " + f.Name,
				"description": kind + " in the owner's Agent Hub (" + f.Path + ")", "mimeType": "text/markdown", "size": f.Size})
		}
	}
	add("Shared rules", hub.Rules)
	add("Memories", hub.Memories)
	add("Guide", hub.Guides)
	for _, s := range hub.Sessions {
		add("Session "+s.Slug, s.Files)
	}
	return out
}

func (e *mcpEnv) readResource(ctx context.Context, uri string) (map[string]any, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || !filepath.IsAbs(u.Path) {
		return nil, errors.New("unknown resource")
	}
	text, err := e.hubText(ctx, u.Path)
	if err != nil {
		return nil, err
	}
	return map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "text/markdown", "text": text}}}, nil
}

// --- agent_rules ---

// projectRuleNames are the rules files agents read in a project, in the order shown.
var projectRuleNames = []string{"AGENTS.md", "AGENTS.override.md", "CLAUDE.md", "CLAUDE.local.md", "GEMINI.md", "QWEN.md", ".github/copilot-instructions.md"}

func toolAgentRules(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	var b strings.Builder
	hub, _ := e.hubOverview(ctx)
	if len(hub.Rules) > 0 {
		if text, err := e.hubText(ctx, hub.Rules[0].Path); err == nil {
			fmt.Fprintf(&b, "# Shared rules: %s\n\n%s\n\n", hub.Rules[0].Path, strings.TrimSpace(text))
		}
	}
	if argBool(a, "memories") {
		for _, m := range hub.Memories {
			if text, err := e.hubText(ctx, m.Path); err == nil {
				fmt.Fprintf(&b, "# Memories: %s\n\n%s\n\n", m.Path, strings.TrimSpace(text))
			}
		}
	} else if len(hub.Memories) > 0 {
		fmt.Fprintf(&b, "(Memories: %s — pass memories=true or hub_read.)\n\n", hub.Memories[0].Path)
	}
	if len(hub.Guides) > 0 {
		b.WriteString("# Guides (read the ones the rules say apply, with hub_read)\n\n")
		for _, g := range hub.Guides {
			fmt.Fprintf(&b, "- %s\n", g.Path)
		}
		b.WriteString("\n")
	}
	folder := argString(a, "folder")
	if folder == "" {
		folder, _ = os.Getwd()
	}
	if folder != "" {
		if !filepath.IsAbs(folder) {
			return nil, errors.New("folder must be an absolute path")
		}
		home, _ := os.UserHomeDir()
		var dirs []string
		for d := filepath.Clean(folder); ; d = filepath.Dir(d) {
			dirs = append(dirs, d)
			if d == home || d == filepath.Dir(d) {
				break
			}
		}
		total := 0
		for i := len(dirs) - 1; i >= 0; i-- { // outermost first, as agents read them
			for _, n := range projectRuleNames {
				p := filepath.Join(dirs[i], n)
				st, err := os.Stat(p)
				if err != nil || !st.Mode().IsRegular() || st.Size() > 512<<10 || total > 256<<10 {
					continue
				}
				if dirs[i] == home && (n == "AGENTS.md" || n == "CLAUDE.md") {
					continue // the home's rules are the shared ones above, or the owner's own
				}
				text, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				total += len(text)
				fmt.Fprintf(&b, "# Project rules: %s\n\n%s\n\n", p, strings.TrimSpace(string(text)))
			}
		}
	}
	if b.Len() == 0 {
		return "No shared or project rules found.", nil
	}
	return b.String(), nil
}
