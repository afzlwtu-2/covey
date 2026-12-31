package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

	"covey/internal/firewall"
	"covey/internal/migrate"
	"covey/internal/storage"
	"covey/protocol"
)

// migrateCommand is `covey-core migrate [--pending]`. It needs no identity: the app asks on
// the first start of a new install, before it has one.
func migrateCommand(state string, s *storage.Store, a []string) error {
	switch {
	case len(a) == 0:
		return output(runMigrations(context.Background(), s, state))
	case len(a) == 1 && a[0] == "--pending":
		steps, fresh, err := migrate.Pending(s)
		if err != nil {
			return err
		}
		return output(map[string]any{"version": protocol.AppVersion, "fresh": fresh, "pending": steps})
	}
	return errors.New("migrate [--pending]")
}

// runMigrations carries this device's state forward to the running version. The app runs it
// in the foreground after an update (`covey-core migrate`, before it opens); a Linux daemon also
// calls it on every start for headless installs, while the Android agent defers to the app
// (`agent --defer-migrations`). It is safe to run in any order, at any time.
func runMigrations(ctx context.Context, s *storage.Store, state string) migrate.Report {
	env := &migrate.Env{Store: s, State: state, Version: protocol.AppVersion}
	if runtime.GOOS == "linux" {
		env.Reload = func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
		}
		env.OpenFirewall = func(ctx context.Context) (bool, error) {
			// Never prompts: the daemon runs with nobody at the screen.
			res := firewall.Run(ctx, "open", firewall.DefaultPort, false)
			if res.NeedsRoot {
				return false, nil
			}
			if res.Error != "" {
				return false, errors.New(res.Error)
			}
			return true, nil
		}
	}
	rep, err := migrate.Run(ctx, env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "{\"migrate_error\":%q}\n", err.Error())
	}
	if len(rep.Ran) > 0 || len(rep.Failed) > 0 {
		b, _ := json.Marshal(map[string]any{"migrated": rep})
		fmt.Fprintln(os.Stderr, string(b))
	}
	return rep
}
