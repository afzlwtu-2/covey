//go:build !slim || backup

// Commands of the Backup and restore add-on.
package main

import (
	"covey/internal/bootstrap"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

func init() {
	builtIn["backup"] = true
	addEarly(func(g *cliFlags, a []string) error {
		switch a[1] {
		case "list":
			fs := flag.NewFlagSet("termux-backup list", flag.ContinueOnError)
			subpath := fs.String("path", "", "relative path inside Termux Home")
			if err := fs.Parse(a[2:]); err != nil {
				return err
			}
			entries, err := bootstrap.ListTermuxBackupEntries(*g.state, *subpath)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"entries":          entries,
				"default_excludes": bootstrap.DefaultTermuxBackupExcludes,
			})
		case "create":
			fs := flag.NewFlagSet("termux-backup create", flag.ContinueOnError)
			specJSON := fs.String("spec", "", "optional JSON TermuxBackupOptions")
			if err := fs.Parse(a[2:]); err != nil {
				return err
			}
			var opts bootstrap.TermuxBackupOptions
			if strings.TrimSpace(*specJSON) != "" {
				if err := json.Unmarshal([]byte(*specJSON), &opts); err != nil {
					return fmt.Errorf("invalid backup spec: %w", err)
				}
			}
			report, err := bootstrap.WriteTermuxBackupWithOptions(*g.state, os.Stdout, opts)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stderr).Encode(report)
		case "restore":
			info, err := bootstrap.RestoreTermuxBackup(*g.state, os.Stdin)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(info)
		}
		return errors.New("termux-backup list|create|restore")
	}, "termux-backup")
	addEarly(func(g *cliFlags, a []string) error {
		// Runs before the store opens, so a restore never replaces a
		// database this process holds.
		return appBackupCommand(*g.state, a)
	}, "app-backup")
}
