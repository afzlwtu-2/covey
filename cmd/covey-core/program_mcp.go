//go:build !slim || agents || mcp

// The Covey MCP add-on: `covey mcp` for coding agents, its keys and connecting agents to it. The Agents add-on's program contains it too, so a device with Agents needs no second one.
package main

import (
	"covey/internal/auth"
	"covey/internal/storage"
)

func init() {
	builtIn["mcp"] = true
	agentServices["mcp"] = agentService{start: serveMCPKeys}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		// An MCP server on stdio for the coding agent that started it.
		return mcpMain(s, *g.state, id, func() (string, string) {
			if savedIface, savedCIDR := savedLANContext(*g.state); savedIface != "" {
				return savedIface, savedCIDR
			}
			return agentLANContext(*g.state)
		})
	}, "mcp")
	addEarly(func(g *cliFlags, a []string) error {
		if len(a) < 2 {
			return errNotEarly
		}
		return mcpSetupCommand(*g.state, a[1:])
	}, "mcp")
}
