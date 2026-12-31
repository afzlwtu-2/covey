//go:build linux && !android && (!slim || tray || actions || agents || mcp)

// The desktop app's and the tray's names on the session bus, for commands that show or refresh them.
package main

import "github.com/godbus/dbus/v5"

// The desktop app's GApplication ID and the D-Bus name of the running tray.
const (
	appBusName  = "com.afzaltahir.covey"
	appBusPath  = "/com/afzaltahir/covey"
	trayBusName = "com.afzaltahir.covey.Tray"
	trayBusPath = "/com/afzaltahir/covey/Tray"
)

func nameOwned(conn *dbus.Conn, name string) bool {
	var owned bool
	return conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&owned) == nil && owned
}
