//go:build linux && !android

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"covey/internal/appbackup"
	"covey/internal/bootstrap"
)

// earlierStateName is the folder installs from before the Covey rename keep their
// identity, pairings and database in, under the user's data home.
const earlierStateName = "devicebridge"

// TEMPORARY MIGRATION (added in 0.0.8): remove in 0.0.9, once every install has run it.
//
// migrateStateCommand moves that folder to the current name and repoints the agent
// service, tray, launcher and sync settings at it. It is safe to run again: it does
// nothing when there is no earlier folder, and it never overwrites an existing one.
//
// migrate-state
func migrateStateCommand([]string) error {
	earlier := filepath.Join(dataHome(), earlierStateName)
	current := filepath.Join(dataHome(), "covey")
	if info, err := os.Stat(earlier); err != nil || !info.IsDir() {
		return output(map[string]any{"migrated": false, "reason": "no earlier state folder"})
	}
	if _, err := os.Lstat(current); err == nil {
		return output(map[string]any{"migrated": false, "reason": current + " already exists; nothing was moved"})
	}
	systemctl := func(args ...string) error {
		return exec.Command("systemctl", append([]string{"--user"}, args...)...).Run()
	}
	const trayUnit = `app-covey\x2dtray@autostart.service`
	agentWasActive := systemctl("is-active", "--quiet", bootstrap.AgentUnit) == nil
	trayWasActive := systemctl("is-active", "--quiet", trayUnit) == nil
	if agentWasActive {
		_ = systemctl("stop", bootstrap.AgentUnit)
	}
	if trayWasActive {
		_ = systemctl("stop", trayUnit)
	}
	if err := os.Rename(earlier, current); err != nil {
		if agentWasActive {
			_ = systemctl("start", bootstrap.AgentUnit)
		}
		return err
	}
	var problems []string
	pairs := [][2]string{}
	for _, end := range []string{"/", `"`, "<", "'", " ", "\n"} {
		pairs = append(pairs, [2]string{earlier + end, current + end})
	}
	files, err := appbackup.RewriteTextFiles(current, pairs)
	if err != nil {
		problems = append(problems, "settings: "+err.Error())
	}
	for _, f := range []string{
		filepath.Join(configHome(), "systemd", "user", bootstrap.AgentUnit),
		trayAutostartPath(),
		filepath.Join(dataHome(), "applications", "covey.desktop"),
	} {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if next := strings.ReplaceAll(string(raw), earlier, current); next != string(raw) {
			if err := os.WriteFile(f, []byte(next), 0o644); err != nil {
				problems = append(problems, filepath.Base(f)+": "+err.Error())
			}
		}
	}
	_ = systemctl("daemon-reload")
	if agentWasActive {
		if err := systemctl("start", bootstrap.AgentUnit); err != nil {
			problems = append(problems, "agent service: "+err.Error())
		}
	}
	if trayWasActive {
		_ = systemctl("start", trayUnit)
	}
	out := map[string]any{"migrated": true, "from": earlier, "to": current, "settings_files_updated": files}
	if len(problems) > 0 {
		out["problems"] = problems
		return output(out)
	}
	return output(out)
}
