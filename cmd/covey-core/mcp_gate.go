//go:build !slim || agents || mcp

// The Covey MCP's `mcp` tool: the owner's other MCP servers and Covey's less used tools, reached through one tool so that no agent loads them at its start. Servers a project has on show their tools directly, from what they said when they last ran.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"covey/internal/agentchat"
	"covey/internal/mcpgate"
)

const (
	// Clients cut longer texts (Claude Code at 2 KB each).
	mcpTextMax = 2048
	// directNameMax keeps "mcp__covey__SERVER__TOOL" within the 64 characters models accept.
	directNameMax = 52
	// serverNotesMax is how much of a server's own instructions action=tools passes on.
	serverNotesMax = 4000
	// toolLinesMax is where a list of tools turns into their names alone.
	toolLinesMax = 6000
)

// coreTools are the Covey tools every agent sees; the others are listed by
// `mcp action=tools server=covey` and stay callable by name.
var coreTools = map[string]bool{"session_start": true, "requests": true, "project_lock": true, "ask_user": true, "ask_result": true,
	"notify_user": true, "chat_summary": true, "background_chat": true, "devices_list": true, "run_command": true, "browser": true,
	"credential_run": true, "credential_check": true, "hub_read": true, "hub_write": true, "memory_add": true, "covey_cli": true, "mcp": true}

// needsAgents are the listed tools that only work with the Agents add-on (its chats, requests and
// credentials); without it they would only cost room.
var needsAgents = map[string]bool{"requests": true, "ask_user": true, "ask_result": true, "chat_summary": true, "background_chat": true,
	"credential_run": true, "credential_check": true}

func gateTool() mcpTool {
	return mcpTool{Name: "mcp", Description: "Every other MCP server of the owner, and Covey's less used tools (server=covey). Nothing is loaded before you use it. " +
		"action=list: the servers and what each is for. tools: a server's tools in one line each (query filters; tool=NAME gives its full input schema). " +
		"call: run tool with arguments; the server starts at its first call and stays for this session. " +
		"on / off: show a server's tools directly in this project's chats from their start; use on only for a server the project keeps needing. stop: end a server.",
		Schema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action":    map[string]any{"type": "string", "enum": []string{"list", "tools", "call", "on", "off", "stop"}},
			"server":    map[string]any{"type": "string"},
			"tool":      map[string]any{"type": "string"},
			"arguments": map[string]any{"type": "object", "description": "call: the tool's own arguments."},
			"query":     map[string]any{"type": "string", "description": "tools: words to match in names and descriptions."},
		}}, run: toolGate}
}

// rawResult is an MCP result passed on as another server gave it.
type rawResult json.RawMessage

// useGate prepares the other servers for this session.
func (e *mcpEnv) useGate() *mcpgate.Gate {
	e.gateMu.Lock()
	defer e.gateMu.Unlock()
	if e.gate == nil {
		home, _ := os.UserHomeDir()
		dir, _ := os.Getwd()
		if e.folder != "" {
			dir = e.folder
		}
		agent := clientAgent(e.client)
		if agent == "" && !e.byKey {
			agent = ancestorAgent(os.Getpid())
		}
		e.gate = &mcpgate.Gate{Home: home, State: e.state, Agent: agent, Dir: dir, Project: gateProject(dir), Changed: e.toolsChanged}
	}
	return e.gate
}

// gateProject is the folder whose choices count: the project's root, or the folder itself.
func gateProject(dir string) string {
	root, _ := projectRoot(dir)
	return agentchat.ProjectFolder(root)
}

func (e *mcpEnv) toolsChanged() {
	if e.notify != nil {
		e.notify("notifications/tools/list_changed")
	}
}

// directTools are the tools of the servers this project has on.
func (e *mcpEnv) directTools() []mcpTool {
	g := e.useGate()
	servers, err := g.Servers()
	if err != nil {
		return nil
	}
	var out []mcpTool
	for _, s := range servers {
		if !s.On || s.Loaded {
			continue
		}
		l, ok := g.Known(s.Name)
		if !ok {
			e.learn(s.Name)
			continue
		}
		for _, t := range l.Tools {
			name := s.Name + "__" + t.Name
			if len(name) > directNameMax {
				continue // reachable through action=call
			}
			schema := map[string]any{"type": "object"}
			_ = json.Unmarshal(t.Schema, &schema)
			about, _ := clip(t.Description, mcpTextMax-4)
			out = append(out, mcpTool{Name: name, Description: about, Schema: schema, run: func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
				return e.gateCall(ctx, s.Name, t.Name, a)
			}})
		}
	}
	return out
}

// learn starts a server once in the background to hear what it offers.
func (e *mcpEnv) learn(name string) {
	e.gateMu.Lock()
	defer e.gateMu.Unlock()
	if e.learning[name] {
		return
	}
	if e.learning == nil {
		e.learning = map[string]bool{}
	}
	e.learning[name] = true
	g := e.gate
	go func() {
		if _, err := g.Tools(context.Background(), name); err == nil {
			e.toolsChanged()
		}
	}()
}

func clip(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…", true
}

func (e *mcpEnv) gateCall(ctx context.Context, server, tool string, args map[string]any) (any, error) {
	g := e.useGate()
	raw, err := g.Call(ctx, server, tool, args)
	hint := func() string {
		if l, ok := g.Known(server); ok {
			for _, t := range l.Tools {
				if t.Name == tool {
					return "\nIts input: " + string(t.Schema)
				}
			}
			return "\n" + server + " has no tool " + tool + " (action=tools)."
		}
		return ""
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w%s", server, err, hint())
	}
	var res struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(raw, &res) == nil && res.IsError {
		// A wrong call is repaired at once with the schema at hand.
		var full map[string]any
		if json.Unmarshal(raw, &full) == nil {
			content, _ := full["content"].([]any)
			full["content"] = append(content, map[string]any{"type": "text", "text": strings.TrimSpace(hint())})
			raw, _ = json.Marshal(full)
		}
	}
	return rawResult(raw), nil
}

func toolGate(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	g := e.useGate()
	action, server, tool := argString(a, "action"), argString(a, "server"), argString(a, "tool")
	if action != "list" && server == "" {
		return nil, errors.New("server is required (action=list)")
	}
	if server == "covey" {
		return gateCovey(ctx, e, action, tool, a)
	}
	switch action {
	case "list":
		servers, err := g.Servers()
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		for _, s := range servers {
			b.WriteString(s.Name)
			if s.About != "" {
				b.WriteString(": " + s.About)
			}
			var is []string
			if s.Tools > 0 {
				is = append(is, fmt.Sprintf("%d tools", s.Tools))
			}
			switch {
			case s.Loaded:
				is = append(is, "your own config loads it: call it directly")
			case s.On:
				is = append(is, "on in this project: its tools are "+s.Name+"__NAME")
			}
			if s.Running {
				is = append(is, "running")
			}
			if len(is) > 0 {
				b.WriteString(" (" + strings.Join(is, "; ") + ")")
			}
			b.WriteString("\n")
		}
		b.WriteString("covey: Covey's less used tools: " + strings.Join(extraNames(), ", ") + "\n")
		return b.String(), nil
	case "tools":
		l, err := g.Tools(ctx, server)
		if err != nil {
			return nil, err
		}
		if tool != "" {
			for _, t := range l.Tools {
				if t.Name == tool {
					return t.Name + ": " + t.Description + "\nInput: " + string(t.Schema), nil
				}
			}
			return nil, fmt.Errorf("%s has no tool %q", server, tool)
		}
		lines := gateLines(l.Tools, argString(a, "query"))
		if notes := strings.TrimSpace(l.Instructions); notes != "" && argString(a, "query") == "" {
			notes, _ = clip(notes, serverNotesMax)
			lines += "\nHow to use it, says the server:\n" + notes + "\n"
		}
		return lines, nil
	case "call":
		if tool == "" {
			return nil, errors.New("tool is required (action=tools)")
		}
		args, _ := a["arguments"].(map[string]any)
		return e.gateCall(ctx, server, tool, args)
	case "on", "off":
		if e.background(ctx) != "" {
			return nil, errors.New("a background chat uses servers with action=call and leaves the project's choice alone")
		}
		servers, err := g.Servers()
		if err != nil {
			return nil, err
		}
		known := server == mcpgate.Connectors || slices.ContainsFunc(servers, func(s mcpgate.Server) bool { return s.Name == server })
		if !known {
			return nil, fmt.Errorf("there is no MCP server %q (action=list)", server)
		}
		if action == "on" && server != mcpgate.Connectors {
			if _, err := g.Tools(ctx, server); err != nil { // it must work before it is on
				return nil, err
			}
		}
		if err := mcpgate.SetProject(mcpgate.Hub(g.Home), g.Project, server, action == "on"); err != nil {
			return nil, err
		}
		e.toolsChanged()
		if server == mcpgate.Connectors {
			return "Claude.ai connectors are " + action + " for " + g.Project + " from the next start of a Claude Code chat.", nil
		}
		return fmt.Sprintf("%s is %s for %s. If its tools do not show in this session, action=call reaches them.", server, action, g.Project), nil
	case "stop":
		g.Stop(server)
		return server + " is stopped; the next call starts it again.", nil
	}
	return nil, fmt.Errorf("unknown action %q: list, tools, call, on, off or stop", action)
}

func gateLines(tools []mcpgate.Tool, query string) string {
	words := strings.Fields(strings.ToLower(query))
	var b strings.Builder
	for _, t := range tools {
		text := strings.ToLower(t.Name + " " + t.Description)
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			continue
		}
		b.WriteString(t.Signature() + "\n")
	}
	switch {
	case b.Len() == 0:
		return "No tool matches.\n"
	case b.Len() > toolLinesMax:
		var names []string
		for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			name, _, _ := strings.Cut(line, "(")
			names = append(names, name)
		}
		return fmt.Sprintf("%d tools; query narrows them down and shows what they do:\n%s\n", len(names), strings.Join(names, ", "))
	}
	return b.String()
}

func extraTools() []mcpTool {
	return slices.DeleteFunc(mcpTools(), func(t mcpTool) bool { return t.hidden || coreTools[t.Name] })
}

func extraNames() []string {
	var out []string
	for _, t := range extraTools() {
		out = append(out, t.Name)
	}
	return out
}

// gateCovey answers for Covey's own tools that are not listed on their own.
func gateCovey(ctx context.Context, e *mcpEnv, action, tool string, a map[string]any) (any, error) {
	var tools []mcpgate.Tool
	for _, t := range mcpTools() {
		in := t.Schema
		if t.full != nil {
			in = t.full
		}
		schema, _ := json.Marshal(in)
		v := mcpgate.Tool{Name: t.Name, Description: t.Description, Schema: schema}
		if t.Name == tool {
			switch action {
			case "tools":
				return t.Name + ": " + t.Description + "\nInput: " + string(schema), nil
			case "call":
				args, _ := a["arguments"].(map[string]any)
				if args == nil {
					args = map[string]any{}
				}
				return t.run(ctx, e, args)
			}
		}
		if !t.hidden && !coreTools[t.Name] {
			tools = append(tools, v)
		}
	}
	if tool == "" && action == "tools" {
		return gateLines(tools, argString(a, "query")), nil
	}
	if tool != "" {
		return nil, fmt.Errorf("covey has no tool %q", tool)
	}
	return nil, errors.New("server=covey takes action=tools or action=call with a tool")
}
