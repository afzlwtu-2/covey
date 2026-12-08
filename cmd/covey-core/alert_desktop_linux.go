//go:build linux && !android

// Shows an alert from a paired device as a Linux desktop notification.
package main

import (
	"github.com/godbus/dbus/v5"

	"covey/internal/alerts"
)

func desktopAlert(a alerts.Alert) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return
	}
	defer conn.Close()
	title, body := alertText(a)
	urgency := byte(1)
	if a.Kind == alerts.KindApproval || a.Kind == alerts.KindQuestion {
		urgency = 2
	}
	_ = conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").Call(
		"org.freedesktop.Notifications.Notify", 0, "Covey", uint32(0), "covey", title, body,
		[]string{}, map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}, int32(15000)).Err
}
