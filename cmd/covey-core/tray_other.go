//go:build !linux || android

package main

import "errors"

func trayCommand(string, []string) error {
	return errors.New("the tray indicator is available on Linux desktops")
}

func linuxIntegrateCommand(string, []string) error {
	return errors.New("desktop integration is available on Linux desktops")
}

func migrateStateCommand([]string) error {
	return errors.New("state folder migration is available on Linux desktops")
}
