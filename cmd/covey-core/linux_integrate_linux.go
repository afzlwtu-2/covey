//go:build linux && !android

package main

import (
	"bufio"
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"covey/internal/linuxtray"
)

// linuxIntegrateCommand keeps the desktop integration current: the Covey
// launcher and icon and the tray's login entry. The app runs it on each start;
// it changes nothing when everything is current.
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
// pre-rename covey.desktop when it starts an app in the same folder.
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
