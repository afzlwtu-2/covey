//go:build !linux || android

// The Linux desktop integration that other systems do not have.
package main

import "errors"

// followTray has nothing to show or hide here.
func followTray(string, bool) error { return nil }

func removeLauncher(string) error { return nil }

func linuxIntegrateCommand(string, []string) error {
	return errors.New("desktop integration is available on Linux desktops")
}

func writeCLIWrapper(string) (bool, error) { return false, nil }
