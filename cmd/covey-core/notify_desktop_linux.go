//go:build linux && !android

package main

import (
	"github.com/godbus/dbus/v5"

	"devicebridge/internal/server"
)

// desktopNotify shows an alert from a paired device as a desktop notification.
func desktopNotify(n server.Notification) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return
	}
	defer conn.Close()
	title, body := notificationText(n)
	_ = conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").Call(
		"org.freedesktop.Notifications.Notify", 0, "Covey", uint32(0), "covey-symbolic", title, body,
		[]string{}, map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(1))}, int32(10000)).Err
}
