//go:build !slim || agents || mcp

// `covey hub lint`: checks the Agent Hub's shared rules, guides and memories for rules said twice, broken paths, unknown Covey MCP tool names, guides nothing links to and files over their size budget.
package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Size budgets for the files every session loads.
var hubBudgets = map[string]int{"AGENTS.md": 4 << 10, "memories/MEMORIES.md": 4 << 10}

type hubIssue struct {
	Kind   string `json:"kind"` // duplicate, broken_path, unknown_tool, unlinked_guide, over_budget
	File   string `json:"file"`
	Detail string `json:"detail"`
}

var (
	reTick        = regexp.MustCompile("`([^`\n]+)`")
	reToolName    = regexp.MustCompile(`^[a-z]+(?:_[a-z]+)+$`)
	reWord        = regexp.MustCompile(`[a-z0-9]+`)
	reSentenceEnd = regexp.MustCompile(`[.;:!?]\s+`)
)

// coveyToolPrefixes mark backticked names that refer to Covey MCP tools.
var coveyToolPrefixes = []string{"session_", "project_", "credential_", "hub_", "device_", "devices_", "browser_", "files_", "port_", "ports_", "ask_", "memory_", "tool_", "chat_", "sessions_", "adb_", "env_", "notify_", "agent_", "run_", "signin_", "signins_", "mcp_", "cli_", "covey_"}

type hubDoc struct {
	rel  string
	text string
}

func readHubDocs(dir string) []hubDoc {
	var docs []hubDoc
	add := func(rel string) {
		if b, err := os.ReadFile(filepath.Join(dir, rel)); err == nil {
			docs = append(docs, hubDoc{rel, string(b)})
		}
	}
	add("AGENTS.md")
	for _, pattern := range []string{"memories/*.md", "guides/*.md"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		sort.Strings(matches)
		for _, m := range matches {
			rel, _ := filepath.Rel(dir, m)
			add(rel)
		}
	}
	return docs
}

// sentences splits Markdown into normalized sentences of at least minWords words.
func sentences(text string, minWords int) [][]string {
	var out [][]string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*#>|0123456789. "))
		if strings.HasPrefix(line, "|") {
			continue
		}
		for _, s := range reSentenceEnd.Split(line, -1) {
			words := reWord.FindAllString(strings.ToLower(s), -1)
			if len(words) >= minWords {
				out = append(out, words)
			}
		}
	}
	return out
}

func overlap(a, b []string) float64 {
	set := map[string]bool{}
	for _, w := range a {
		set[w] = true
	}
	inter, union := 0, len(set)
	seen := map[string]bool{}
	for _, w := range b {
		if seen[w] {
			continue
		}
		seen[w] = true
		if set[w] {
			inter++
		} else {
			union++
		}
	}
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// hubLint checks the hub at dir; tools are the Covey MCP tool names (nil skips that check).
func hubLint(dir, home string, tools map[string]bool) []hubIssue {
	docs := readHubDocs(dir)
	var issues []hubIssue
	for _, d := range docs {
		if limit, ok := hubBudgets[d.rel]; ok && len(d.text) > limit {
			issues = append(issues, hubIssue{"over_budget", d.rel, strconv.Itoa(len(d.text)) + " bytes, budget " + strconv.Itoa(limit)})
		}
		for _, line := range strings.Split(d.text, "\n") {
			remote := reRemote.MatchString(line)
			for _, m := range reTick.FindAllStringSubmatch(line, -1) {
				issues = append(issues, lintToken(d, strings.TrimSpace(m[1]), remote, home, tools)...)
			}
		}
	}
	return append(issues, lintLinks(docs)...)
}

// reRemote marks lines about other hosts, whose ~ paths are not on this device.
var reRemote = regexp.MustCompile(`(?i)\b(dubai|singapore|relays?|server|phones?|poco|vivo|termux)\b|\w@\w`)

func lintToken(d hubDoc, tok string, remote bool, home string, tools map[string]bool) []hubIssue {
	// Paths under ~ or the home folder must exist (paths on other hosts are skipped).
	if strings.HasPrefix(tok, "~/") || strings.HasPrefix(tok, home+"/") {
		p := strings.TrimRight(strings.Fields(tok)[0], ".,;:)")
		if remote || strings.ContainsAny(p, "<>*{}…|") || strings.Contains(p, "...") {
			return nil
		}
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(home, p[2:])
		}
		if _, err := os.Stat(p); err != nil {
			return []hubIssue{{"broken_path", d.rel, tok}}
		}
		return nil
	}
	if tools == nil || !reToolName.MatchString(tok) || tools[tok] || !strings.Contains(strings.ToLower(d.text), "covey mcp") {
		return nil
	}
	for _, prefix := range coveyToolPrefixes {
		if strings.HasPrefix(tok, prefix) {
			return []hubIssue{{"unknown_tool", d.rel, tok}}
		}
	}
	return nil
}

// lintLinks finds unlinked guides and rules said in two files.
func lintLinks(docs []hubDoc) []hubIssue {
	var issues []hubIssue
	// Guides something links to by name.
	for _, d := range docs {
		if !strings.HasPrefix(d.rel, "guides/") {
			continue
		}
		name := filepath.Base(d.rel)
		linked := false
		for _, o := range docs {
			if o.rel != d.rel && strings.Contains(o.text, name) {
				linked = true
				break
			}
		}
		if !linked {
			issues = append(issues, hubIssue{"unlinked_guide", d.rel, "no rule, guide or memory names " + name})
		}
	}
	// The same rule in two files (AGENTS.md against memories and guides; memories against guides).
	for i, a := range docs {
		as := sentences(a.text, 8)
		for _, b := range docs[i+1:] {
			if strings.HasPrefix(a.rel, "guides/") && strings.HasPrefix(b.rel, "guides/") {
				continue // guides may restate each other's details
			}
			for _, sa := range as {
				for _, sb := range sentences(b.text, 8) {
					if overlap(sa, sb) >= 0.75 {
						issues = append(issues, hubIssue{"duplicate", b.rel, "repeats " + a.rel + ": \"" + clipText(strings.Join(sb, " "), 120) + "\""})
					}
				}
			}
		}
	}
	return issues
}

// mcpToolNames are every Covey MCP tool name, listed or kept as an alias.
func mcpToolNames() map[string]bool {
	names := map[string]bool{}
	for _, t := range mcpTools() {
		names[t.Name] = true
	}
	return names
}
