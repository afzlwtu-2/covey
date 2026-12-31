//go:build !slim || agents

// Commands of the Agents add-on: chats, credentials and terminal hooks.
package main

import (
	"covey/internal/auth"
	"covey/internal/storage"
	"os"
)

func init() {
	builtIn["agents"] = true
	agentServices["agents"] = newAgentsService()
	addEarly(func(g *cliFlags, a []string) error {
		// Talks to the running agent over its private socket; no store access.
		return chatCommand(*g.state, a, os.Stdin)
	}, "chat")
	addEarly(func(g *cliFlags, a []string) error {
		// Run by an agent in a Covey chat: the device operating the chat.
		return operatorCommand(*g.state, a[1:], os.Stdin)
	}, "operator")
	addEarly(func(g *cliFlags, a []string) error {
		if !agentsOpensPicker(a[1:]) {
			return errNotEarly
		}
		// On a terminal, `covey agents` is the chat list that opens agents' own CLIs.
		return aiCommand(*g.state, a[1:])
	}, "agents")
	addEarly(func(g *cliFlags, a []string) error {
		// Run by Claude Code as a hook in a terminal, or by the owner for the report.
		return stuckCommand(*g.state, a[1:], os.Stdin, os.Stdout)
	}, "stuck")
	addEarly(func(g *cliFlags, a []string) error {
		// Run by Claude Code, Qwen Code and Antigravity in a terminal for their status line.
		return statuslineCommand(*g.state, a[1:])
	}, "statusline")
	addEarly(func(g *cliFlags, a []string) error {
		// Starts an agent's own CLI on this terminal, through the running agent.
		return aiCommand(*g.state, a[1:])
	}, "ai")
	addEarly(func(g *cliFlags, a []string) error {
		// The Agent Hub migration (~/.afzl-covey) and the agents' rules links on this device.
		return hubCommand(*g.state, a[1:])
	}, "hub")
	addEarly(func(g *cliFlags, a []string) error {
		// The browser an agent drives on this device (`covey mcp` reaches it over agent SSH).
		return browserCommand(*g.state, a)
	}, "browser-endpoint", "browser-stop", "browser-profiles", "browser-sync")
	addEarly(func(g *cliFlags, a []string) error {
		// The agents' interaction mode on this device (replaces ~/.agent-mode).
		return modeCommand(*g.state, a[1:])
	}, "mode")
	addEarly(func(g *cliFlags, a []string) error {
		// The Agent Hub's credentials, through the running agent; no store access.
		return secretCommand(*g.state, a[1:], os.Stdin)
	}, "secret")
	addEarly(func(g *cliFlags, a []string) error {
		// Hooks run this on every agent turn; it only touches files under STATE/alerts.
		return notifyCommand(*g.state, a)
	}, "notify")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return agentsCommand(s, *g.state, a, os.Stdin, g.peerDialer(s, id))
	}, "agents")
}
