//go:build !slim || agents || mcp

// Which Covey commands agents may run through the MCP's covey_cli: pairing, identity and what this device has installed stay with the owner; lists stay readable.
package main

import (
	"fmt"
	"slices"
)

// cliDenied are commands an agent may not run through covey_cli: they change who this device
// is or which devices it trusts, approve what another device asks for, start servers, or restore
// and remove state.
var cliDenied = map[string]bool{
	"agent": true, "mcp": true, "init": true, "identity": true, "migrate": true, "app-backup": true, "export": true,
	"invite": true, "pair": true, "approve": true, "revoke": true, "rename-peer": true,
	"ssh-uninstall": true, "ssh-uninstall-host": true, "ssh-bootstrap": true, "firewall": true, "introduce": true,
	"shell-user": true, "secret": true, "hub": true, "ai": true, "agent-terminal": true, "sync-worker": true,
	"wifi-join": true, "link-host": true, "hotspot-stop": true, "link-stop": true, "wifi-restore": true,
	"self-install": true, "finish": true, "relay-pair": true, "tailnet-pair": true, "relay-serve": true, "push-gateway": true,
	"action-approve": true, "guest-terminal-approve": true,
}

// cliReads are the commands that decide which programs run on the owner's devices (add-ons,
// plugins, repositories, presets) with what an agent may still read. A preset can hold plugins'
// secrets and run any command, so only the names of saved ones are readable.
var cliReads = map[string][]string{
	"install":       nil,
	"remove":        nil, // an add-on, or a paired device
	"packages-pull": nil,
	"plugin-data":   nil, // can hold a plugin's secrets
	"app-update":    {"check"},
	"agent-service": {"status"},
	"modules":       {"list"},
	"packages":      {"list"},
	"repo":          {"list", "look"},
	"preset":        {"list"},
}

// cliGuard refuses a covey_cli command that is the owner's to run.
func cliGuard(args []string) error {
	name := args[0]
	if cliDenied[name] {
		return fmt.Errorf("`covey %s` is not available to agents; ask the owner to run it", name)
	}
	reads, owners := cliReads[name]
	switch {
	case owners && len(args) == 1 && len(reads) > 0, owners && len(args) > 1 && slices.Contains(reads, args[1]):
		return nil
	case owners:
		return ownersChoice(name, reads)
	case name == "server-addons" && len(args) > 2:
		return ownersChoice(name, nil)
	case name == "run" && len(args) > 2 && args[2] == "config":
		return fmt.Errorf("a plugin's settings can hold secrets; ask the owner to open them in Settings → Add-ons")
	}
	return nil
}

func ownersChoice(name string, reads []string) error {
	can := ""
	for _, r := range reads {
		can += fmt.Sprintf(" You can read `covey %s %s`.", name, r)
	}
	return fmt.Errorf("`covey %s` changes what is installed, which is the owner's choice: ask them to do it in Settings → Add-ons or in a terminal.%s", name, can)
}
