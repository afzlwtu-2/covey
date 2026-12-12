// `covey hub`: the Agent Hub migration on this device (status, scan, migrate, undo, repair links).
package main

import (
	"errors"
	"os"

	"covey/internal/hubmigrate"
)

const hubUsage = "hub status|scan|migrate|undo ROLLBACK_ID|repair"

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
