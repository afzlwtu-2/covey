// `covey hub`: the Agent Hub migration on this device (status, scan, migrate, undo, repair links) and its MCP registry (mcp list, plan, apply, import).
package main

import (
	"errors"
	"os"
	"path/filepath"

	"covey/internal/hubmigrate"
	"covey/internal/mcpreg"
)

const hubUsage = "hub status|scan|migrate|undo ROLLBACK_ID|repair|mcp list|plan|apply|import"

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
		return output(res)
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

func hubCommand(args []string) error {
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
	case "status":
		return output(hubmigrate.Status(o))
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
	case "undo":
		if len(args) != 2 {
			return errors.New(hubUsage)
		}
		if err := hubmigrate.Undo(o, args[1]); err != nil {
			return err
		}
		return output(map[string]string{"status": "undone", "rollback": args[1]})
	case "repair":
		links, err := hubmigrate.RepairLinks(o)
		if err != nil {
			return err
		}
		return output(map[string]any{"links": links})
	}
	return errors.New(hubUsage)
}
