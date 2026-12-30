//go:build !slim || tray

// Command of the Tray icon add-on.
package main

func init() {
	builtIn["tray"] = true
	addEarly(func(g *cliFlags, a []string) error {
		return trayCommand(*g.state, a[1:])
	}, "tray")
}
