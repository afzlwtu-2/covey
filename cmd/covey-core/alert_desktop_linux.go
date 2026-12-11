//go:build linux && !android

// Shows an alert from a paired device or a local agent chat as a Linux desktop notification: one per chat, replaced by its newer alerts and closed when the chat was answered elsewhere.
package main

import (
	"context"
	"os/exec"
	"sync"
	"time"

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
	timeout := int32(15000)
	if a.Kind == alerts.KindApproval || a.Kind == alerts.KindQuestion {
		urgency = 2
	}
	if a.Kind == alerts.KindAttention {
		// A looping chat stopped by itself: stays up until dismissed, and the tone repeats.
		urgency, timeout = 2, 0
		go desktopAttentionSound()
	}
	var id uint32
	if err := obj.Call("org.freedesktop.Notifications.Notify", 0, "Covey", prev, "covey", title, body,
		[]string{}, map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}, timeout).Store(&id); err == nil && key != "" {
		desktopMu.Lock()
		desktopIDs[key] = id
		if len(desktopIDs) > 200 {
			desktopIDs = map[string]uint32{key: id}
		}
		desktopMu.Unlock()
	}
}

// desktopAttentionSound plays the alert tone a few times (a stopped loop), unless another
// attention tone is playing.
func desktopAttentionSound() {
	if !desktopAttention.TryLock() {
		return
	}
	defer desktopAttention.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := 0; i < 5 && ctx.Err() == nil; i++ {
		if exec.CommandContext(ctx, "canberra-gtk-play", "--id", "dialog-warning", "--description", "Covey").Run() != nil {
			return
		}
		time.Sleep(2 * time.Second)
	}
}

var desktopAttention sync.Mutex
