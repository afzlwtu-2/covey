//go:build linux && !android

// Shows an alert from a paired device or a local agent chat as a Linux desktop notification: one per chat, replaced by its newer alerts and closed when the chat was answered elsewhere.
package main

import (
	"sync"

	"github.com/godbus/dbus/v5"

	"covey/internal/alerts"
)

var (
	desktopMu  sync.Mutex
	desktopIDs = map[string]uint32{} // chat → the notification showing it
)

func desktopAlert(a alerts.Alert) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return
	}
	defer conn.Close()
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	key := ""
	if a.Chat != "" {
		key = a.FromID + "|" + a.Chat
	}
	desktopMu.Lock()
	prev := desktopIDs[key]
	desktopMu.Unlock()
	if a.Kind == alerts.KindClear {
		if prev != 0 {
			_ = obj.Call("org.freedesktop.Notifications.CloseNotification", 0, prev).Err
			desktopMu.Lock()
			delete(desktopIDs, key)
			desktopMu.Unlock()
		}
		return
	}
	title, body := alertText(a)
	urgency := byte(1)
	if a.Kind == alerts.KindApproval || a.Kind == alerts.KindQuestion {
		urgency = 2
	}
	var id uint32
	if err := obj.Call("org.freedesktop.Notifications.Notify", 0, "Covey", prev, "covey", title, body,
		[]string{}, map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}, int32(15000)).Store(&id); err == nil && key != "" {
		desktopMu.Lock()
		desktopIDs[key] = id
		if len(desktopIDs) > 200 {
			desktopIDs = map[string]uint32{key: id}
		}
		desktopMu.Unlock()
	}
}
