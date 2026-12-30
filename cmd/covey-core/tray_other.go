//go:build !linux || android

package main

import "errors"

func trayCommand(string, []string) error {
	return errors.New("the tray indicator is available on Linux desktops")
}

// followTray has nothing to show or hide here.
func followTray(string, bool) error { return nil }

func linuxIntegrateCommand(string, []string) error {
	return errors.New("desktop integration is available on Linux desktops")
}
