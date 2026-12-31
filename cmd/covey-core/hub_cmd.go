//go:build !slim || agents

// `covey hub`: the Agent Hub migration on this device (status, scan, migrate, repair links), export and import of its agents, and its MCP registry (mcp list, plan, apply, import, add-covey).
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"covey/internal/hubmigrate"
	"covey/internal/mcpreg"
)

const hubUsage = "hub status|scan|migrate|repair|lint|export FOLDER [--credentials]|import FILE|OLD_COVEY_FOLDER|mcp list|plan|apply|import|add-covey"

// hubMCPCommand reads and writes the MCP registry; credentials stay masked in its output.
func hubMCPCommand(home string, args []string) error {
	o := mcpreg.Options{Home: home, Hub: filepath.Join(home, ".afzl-covey")}
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		r, err := mcpreg.Ensure(o)
		if err != nil {
			return err
		}
		return output(map[string]any{"path": mcpreg.Path(o.Hub), "targets": mcpreg.Targets(home), "registry": mcpreg.Masked(r)})
	case "plan":
		p, err := mcpreg.MakePlan(o)
		if err != nil {
			return err
		}
		return output(p)
	case "apply":
		res, err := mcpreg.Apply(o)
		if err != nil {
			return err
		}
		// The shared rules are checked whenever agent configs are rewritten.
		return output(map[string]any{"applied": res, "lint": hubLint(o.Hub, home, mcpToolNames())})
	case "add-covey":
		// Covey's own MCP server for every agent on this device, then apply.
		r, err := mcpreg.Ensure(o)
		if err != nil {
			return err
		}
		cmd, err := coveyCLIPath()
		if err != nil {
			return err
		}
		agents := map[string]bool{}
		for _, t := range mcpreg.Targets(home) {
			agents[t.ID] = true
		}
		r.Servers["covey"] = mcpreg.Server{Def: mcpreg.Def{Command: cmd, Args: []string{"mcp"}}, Agents: agents}
		if err := mcpreg.Save(o.Hub, r); err != nil {
			return err
		}
		res, err := mcpreg.Apply(o)
		if err != nil {
			return err
		}
		return output(map[string]any{"command": cmd, "agents": agents, "applied": res})
	case "import":
		r, err := mcpreg.Ensure(o)
		if err != nil {
			return err
		}
		found, errs := mcpreg.ReadAll(home)
		r, added := mcpreg.Import(r, found)
		if err := mcpreg.Save(o.Hub, r); err != nil {
			return err
		}
		return output(map[string]any{"added": added, "errors": errs})
	}
	return errors.New(hubUsage)
}

func hubCommand(state string, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	o := hubmigrate.Options{Home: home}
	if len(args) == 0 {
		return errors.New(hubUsage)
	}
	switch args[0] {
	case "mcp":
		return hubMCPCommand(home, args[1:])
	case "export", "import":
		return hubTransfer(state, args[0], args[1:], os.Stdin)
	case "status":
		return output(hubmigrate.Status(o))
	case "lint":
		issues := hubLint(filepath.Join(home, ".afzl-covey"), home, mcpToolNames())
		if err := output(map[string]any{"issues": issues, "count": len(issues)}); err != nil {
			return err
		}
		if len(issues) > 0 {
			return errors.New("hub lint: " + strconv.Itoa(len(issues)) + " issue(s)")
		}
		return nil
	case "scan":
		s, err := hubmigrate.ScanHome(o)
		if err != nil {
			return err
		}
		return output(s)
	case "migrate":
		s, id, err := hubmigrate.Apply(o)
		if err != nil {
			return err
		}
		return output(map[string]any{"rollback": id, "scan": s})
	case "repair":
		links, err := hubmigrate.RepairLinks(o)
		if err != nil {
			return err
		}
		return output(map[string]any{"links": links})
	}
	return errors.New(hubUsage)
}

// coveyCLIPath is the `covey` command agents start: the CLI wrapper on PATH (it passes this
// device's state), else this binary.
func coveyCLIPath() (string, error) {
	if p, err := exec.LookPath("covey"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, nil
		}
	}
	return "", errors.New("no `covey` command on PATH: open Covey once so it installs it")
}

// mcpConfigCommand prints how to add Covey's MCP server to an agent Covey does not manage.
func mcpConfigCommand() error {
	cmd, err := coveyCLIPath()
	if err != nil {
		return err
	}
	return output(map[string]any{
		"command": cmd, "args": []string{"mcp"},
		"json":   map[string]any{"mcpServers": map[string]any{"covey": map[string]any{"command": cmd, "args": []string{"mcp"}}}},
		"toml":   "[mcp_servers.covey]\ncommand = \"" + cmd + "\"\nargs = [\"mcp\"]\n",
		"claude": "claude mcp add --scope user covey -- " + cmd + " mcp",
		"note":   "Agents Covey manages get it with `covey hub mcp add-covey`. The server gives the agent the owner's shared rules on start.",
	})
}
