//go:build (!linux || android) && (!slim || tray)

package main

import "errors"

func trayCommand(string, []string) error {
	return errors.New("the tray indicator is available on Linux desktops")
}
