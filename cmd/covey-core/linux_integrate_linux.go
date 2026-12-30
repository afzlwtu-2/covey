//go:build linux && !android

package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"covey/internal/appicon"
	"covey/internal/selfexe"
)

// linuxIntegrateCommand keeps the desktop integration current: the Covey
// launcher and icon and, with the Tray icon add-on, its login entry. The app runs it on each start;
// it changes nothing when everything is current.
//
// linux-integrate [--app PATH]
func linuxIntegrateCommand(state string, args []string) error {
	fs := flag.NewFlagSet("linux-integrate", flag.ContinueOnError)
	appPath := fs.String("app", "", "Covey desktop app executable (default: next to covey-core)")
	quiet := fs.Bool("quiet", false, "print nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	self, err := selfexe.Path()
	if err != nil {
		return err
	}
	if *appPath == "" {
		*appPath = filepath.Join(filepath.Dir(self), "covey")
	}
	report := map[string]any{}
	var problems []string
	launch := desktopQuote(*appPath)
	if isPackagedGUI(state, *appPath) {
		launch = desktopQuote(self) + " --state " + desktopQuote(state) + " gui"
	}
	if changed, err := writeLauncher(launch); err != nil {
		problems = append(problems, "launcher: "+err.Error())
	} else {
		report["launcher_updated"] = changed
	}
	if changed, err := writeCLIWrapper(state); err != nil {
		problems = append(problems, "covey command: "+err.Error())
	} else {
		report["cli_updated"] = changed
	}
	if on, err := trayEnabled(state); err == nil && !on {
		if err := removeTrayAutostart(); err != nil {
			problems = append(problems, "tray autostart: "+err.Error())
		}
	} else if data, err := os.ReadFile(trayAutostartPath()); err == nil {
		want := trayExec(self, state, *appPath)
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
	if *quiet {
		if len(problems) > 0 {
			return errors.New(strings.Join(problems, "; "))
		}
		return nil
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

// removeLauncher deletes the app's launcher; its icon stays for the tray.
func removeLauncher(string) error {
	path := filepath.Join(dataHome(), "applications", "covey.desktop")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeLauncher installs covey.desktop, which runs the given command, and its icon.
func writeLauncher(command string) (bool, error) {
	data := dataHome()
	changed := false
	icon := filepath.Join(data, "icons", "hicolor", "192x192", "apps", "covey.png")
	if ok, err := writeIfChanged(icon, appicon.PNG, 0o644); err != nil {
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
		"Exec=" + command,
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

const cliWrapperMarker = "# covey-cli-wrapper (managed by Covey)"

// writeCLIWrapper installs ~/.local/bin/covey: with no arguments it opens the app, otherwise
// it runs the agent's covey-core on this state (for example `covey ssh NAME`). A covey command
// that Covey did not write is left alone.
func writeCLIWrapper(state string) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	path := filepath.Join(home, ".local", "bin", "covey")
	if old, err := os.ReadFile(path); err == nil && !bytes.Contains(old, []byte(cliWrapperMarker)) {
		return false, nil
	}
	cli := filepath.Join(state, "bin", "covey-core")
	if st, err := os.Stat(cli); err != nil || st.Mode()&0o111 == 0 {
		if self, err := selfexe.Path(); err == nil {
			cli = self
		}
	}
	script := "#!/bin/sh\n" + cliWrapperMarker + "\n" +
		"[ \"$#\" -eq 0 ] && set -- gui\n" +
		"exec " + shellWord(cli) + " --state " + shellWord(state) + " \"$@\"\n"
	return writeIfChanged(path, []byte(script), 0o755)
}
