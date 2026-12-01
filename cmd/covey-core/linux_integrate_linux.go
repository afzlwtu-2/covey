//go:build linux && !android

package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"devicebridge/internal/bootstrap"
	"devicebridge/internal/linuxtray"
)

// linuxIntegrateCommand keeps the desktop integration current: the Covey
// launcher and icon, the tray's login entry, and the agent user service. It
// also moves installs from before the Covey rename (devicebridge.desktop,
// devicebridge-agent.service running bridge-agent) to the new names. The
// app runs it on each start; it changes nothing when everything is current.
//
// linux-integrate [--app PATH]
func linuxIntegrateCommand(state string, args []string) error {
	fs := flag.NewFlagSet("linux-integrate", flag.ContinueOnError)
	appPath := fs.String("app", "", "Covey desktop app executable (default: next to covey-core)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if *appPath == "" {
		*appPath = filepath.Join(filepath.Dir(self), "covey")
	}
	report := map[string]any{}
	var problems []string
	if changed, err := writeLauncher(*appPath); err != nil {
		problems = append(problems, "launcher: "+err.Error())
	} else {
		report["launcher_updated"] = changed
	}
	if data, err := os.ReadFile(trayAutostartPath()); err == nil {
		want := "Exec=" + strings.Join([]string{desktopQuote(self), "--state", desktopQuote(state), "tray", "--app", desktopQuote(*appPath)}, " ")
		if !bytes.Contains(data, []byte(want+"\n")) || !bytes.Contains(data, []byte("\nIcon=covey\n")) {
			if err := writeTrayAutostart(self, state, *appPath); err != nil {
				problems = append(problems, "tray autostart: "+err.Error())
			} else {
				report["tray_autostart_updated"] = true
			}
		}
	}
	if renamed, err := renameLegacySidecars(state); err != nil {
		problems = append(problems, "add-ons: "+err.Error())
	} else if len(renamed) > 0 {
		report["addons_renamed"] = renamed
	}
	if migrated, err := migrateAgentService(state, self); err != nil {
		problems = append(problems, "agent service: "+err.Error())
	} else {
		report["agent_service_migrated"] = migrated
	}
	if len(problems) > 0 {
		report["problems"] = problems
	}
	return output(report)
}

func dataHome() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

func configHome() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

// writeLauncher installs covey.desktop and its icon, and removes the
// pre-rename devicebridge.desktop when it starts an app in the same folder.
func writeLauncher(app string) (bool, error) {
	data := dataHome()
	changed := false
	icon := filepath.Join(data, "icons", "hicolor", "192x192", "apps", "covey.png")
	if ok, err := writeIfChanged(icon, linuxtray.IconPNG(), 0o644); err != nil {
		return changed, err
	} else if ok {
		changed = true
	}
	entry := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=Covey",
		"GenericName=Device sharing",
		"Comment=Private file transfer, remote desktop and terminal across your devices",
		"Exec=" + desktopQuote(app),
		"Icon=covey",
		"Terminal=false",
		"Categories=Network;FileTransfer;Utility;",
		"Keywords=transfer;share;phone;android;remote;desktop;terminal;",
		"StartupWMClass=com.afzaltahir.covey",
		"",
	}, "\n")
	launcher := filepath.Join(data, "applications", "covey.desktop")
	if ok, err := writeIfChanged(launcher, []byte(entry), 0o644); err != nil {
		return changed, err
	} else if ok {
		changed = true
	}
	legacy := filepath.Join(data, "applications", "devicebridge.desktop")
	if exe := desktopExec(legacy); exe != "" && filepath.Dir(exe) == filepath.Dir(app) {
		if err := os.Remove(legacy); err != nil {
			return changed, err
		}
		for _, size := range []string{"512x512", "256x256", "192x192", "128x128"} {
			_ = os.Remove(filepath.Join(data, "icons", "hicolor", size, "apps", "devicebridge.png"))
		}
		changed = true
	}
	if changed {
		_ = exec.Command("update-desktop-database", filepath.Join(data, "applications")).Run()
	}
	return changed, nil
}

// desktopExec returns the program a desktop entry's Exec line starts.
func desktopExec(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "Exec=") {
			continue
		}
		exec := strings.TrimPrefix(line, "Exec=")
		if strings.HasPrefix(exec, `"`) {
			if end := strings.Index(exec[1:], `"`); end >= 0 {
				return exec[1 : end+1]
			}
			return ""
		}
		return strings.Fields(exec + " ")[0]
	}
	return ""
}

func writeIfChanged(path string, data []byte, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".covey-")
	if err != nil {
		return false, err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return false, err
	}
	return true, nil
}

// migrateAgentService replaces the pre-rename devicebridge-agent.service
// (ExecStart=STATE/bin/bridge-agent --state STATE …) with
// covey-agent.service running STATE/bin/covey-core agent with the same
// arguments, keeps it enabled and running as before, and removes the old
// unit and binaries. Units it did not install are left alone.
func migrateAgentService(state, self string) (bool, error) {
	units := filepath.Join(configHome(), "systemd", "user")
	legacy := filepath.Join(units, bootstrap.LegacyAgentUnit)
	data, err := os.ReadFile(legacy)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	bin := filepath.Join(state, "bin")
	prefix := "ExecStart=" + filepath.Join(bin, "bridge-agent") + " --state " + state + " "
	var out []string
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			line = "ExecStart=" + filepath.Join(bin, "covey-core") + " agent" + strings.TrimPrefix(line, "ExecStart="+filepath.Join(bin, "bridge-agent"))
			found = true
		}
		out = append(out, line)
	}
	if !found {
		return false, nil
	}
	core, err := os.ReadFile(self)
	if err != nil {
		return false, err
	}
	if _, err := writeIfChanged(filepath.Join(bin, "covey-core"), core, 0o755); err != nil {
		return false, err
	}
	if _, err := writeIfChanged(filepath.Join(units, bootstrap.AgentUnit), []byte(strings.Join(out, "\n")), 0o644); err != nil {
		return false, err
	}
	systemctl := func(args ...string) error {
		return exec.Command("systemctl", append([]string{"--user"}, args...)...).Run()
	}
	active := systemctl("is-active", "--quiet", bootstrap.LegacyAgentUnit) == nil
	enabled := systemctl("is-enabled", "--quiet", bootstrap.LegacyAgentUnit) == nil
	_ = systemctl("disable", "--now", bootstrap.LegacyAgentUnit)
	if err := os.Remove(legacy); err != nil {
		return false, err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return false, fmt.Errorf("systemctl daemon-reload: %w", err)
	}
	if enabled {
		if err := systemctl("enable", bootstrap.AgentUnit); err != nil {
			return false, fmt.Errorf("enable %s: %w", bootstrap.AgentUnit, err)
		}
	}
	if active || enabled {
		if err := systemctl("restart", bootstrap.AgentUnit); err != nil {
			return false, fmt.Errorf("start %s: %w", bootstrap.AgentUnit, err)
		}
	}
	for _, old := range []string{"bridge-agent", "bridge-cli"} {
		_ = os.Remove(filepath.Join(bin, old))
	}
	return true, nil
}

// renameLegacySidecars gives the add-ons the agent service runs beside
// (STATE/bin/bridge-sync, -tailnet, -wg before the rename) their Covey
// names, which covey-core looks for next to itself.
func renameLegacySidecars(state string) ([]string, error) {
	bin := filepath.Join(state, "bin")
	var renamed []string
	for _, role := range []string{"sync", "tailnet", "wg"} {
		old, next := filepath.Join(bin, "bridge-"+role), filepath.Join(bin, "covey-"+role)
		info, err := os.Lstat(old)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if _, err := os.Lstat(next); err == nil {
			if err := os.Remove(old); err != nil {
				return renamed, err
			}
			continue
		}
		if err := os.Rename(old, next); err != nil {
			return renamed, err
		}
		renamed = append(renamed, "covey-"+role)
	}
	return renamed, nil
}
