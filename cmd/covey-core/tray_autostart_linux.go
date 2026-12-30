//go:build linux && !android

// The tray icon's login entry and switch, which Covey itself manages: turning the add-on off must leave neither a process nor a login entry, also when its program is gone.
package main

import (
	"covey/internal/selfexe"
	"covey/internal/storage"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const trayAutorun = "covey-tray.desktop"

// quitBuiltInTray ends a running tray icon; nil when the add-on has its own program.
var quitBuiltInTray func() error

// trayEnabled reports whether the owner added the tray icon (the "tray" add-on).
func trayEnabled(state string) (bool, error) {
	s, err := storage.Open(state)
	if err != nil {
		return false, err
	}
	defer s.Close()
	return s.ModuleEnabled("tray"), nil
}

func removeTrayAutostart() error {
	if err := os.Remove(trayAutostartPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// followTray applies the add-on's switch: on shows the icon now and at login, off leaves neither
// a process nor a login entry. A device without the desktop app gets no icon.
func followTray(state string, on bool) error {
	if !on {
		err := removeTrayAutostart()
		if quitErr := runInProgram(state, "tray", quitBuiltInTray, "tray", "quit"); err == nil && os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
			err = quitErr
		}
		return err
	}
	self, err := selfexe.Path()
	if err != nil {
		return err
	}
	app, _, err := guiPath(state)
	if err != nil {
		return nil
	}
	if err := writeTrayAutostart(self, state, app); err != nil {
		return err
	}
	cmd := exec.Command(self, trayArguments(state, app)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

// trayArguments starts the tray. It finds an app installed as a package itself, whose folder
// changes with each version.
func trayArguments(state, app string) []string {
	args := []string{"--state", state, "tray"}
	if !isPackagedGUI(state, app) {
		args = append(args, "--app", app)
	}
	return args
}

// trayExec is the login entry's command.
func trayExec(self, state, app string) string {
	parts := []string{desktopQuote(self)}
	for _, a := range trayArguments(state, app) {
		if a == state || a == app {
			a = desktopQuote(a)
		}
		parts = append(parts, a)
	}
	return "Exec=" + strings.Join(parts, " ")
}

func trayAutostartPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", trayAutorun)
}

// desktopQuote quotes an Exec argument per the Desktop Entry specification.
func desktopQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", "$", `\$`, "%", "%%")
	return `"` + r.Replace(s) + `"`
}

func writeTrayAutostart(self, state, app string) error {
	path := trayAutostartPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	entry := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=Covey tray",
		"Comment=Quick actions for your Covey devices",
		trayExec(self, state, app),
		"Icon=covey",
		"Terminal=false",
		"NoDisplay=true",
		"X-GNOME-Autostart-enabled=true",
		"X-KDE-autostart-after=panel",
		"",
	}, "\n")
	tmp, err := os.CreateTemp(filepath.Dir(path), ".covey-tray-")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(entry)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
