//go:build linux && !android

// Shows an alert from a paired device or a local agent chat as a Linux desktop notification: one per chat, replaced by its newer alerts and closed when the chat was answered elsewhere. Alerts that need the owner play Covey's chime, open the chat when clicked and put the chat on the tray's "needs you" list (STATE/alerts/attention.json) until it is answered.
package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"covey/internal/alerts"
	"covey/internal/chime"
)

var (
	desktopMu    sync.Mutex
	desktopIDs   = map[string]uint32{} // chat → the notification showing it
	desktopPages = map[uint32]string{} // notification → the Covey page a click opens
	desktopBus   *dbus.Conn            // kept open so clicks on its notifications arrive
)

// desktopConn is the session bus connection notifications go out on, listening for clicks.
func desktopConn() (*dbus.Conn, error) {
	desktopMu.Lock()
	defer desktopMu.Unlock()
	if desktopBus != nil && desktopBus.Connected() {
		return desktopBus, nil
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	_ = conn.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.Notifications"), dbus.WithMatchMember("ActionInvoked"))
	_ = conn.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.Notifications"), dbus.WithMatchMember("NotificationClosed"))
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	go func() {
		for sig := range signals {
			if len(sig.Body) < 2 {
				continue
			}
			id, _ := sig.Body[0].(uint32)
			desktopMu.Lock()
			page := desktopPages[id]
			if sig.Name == "org.freedesktop.Notifications.NotificationClosed" {
				delete(desktopPages, id)
			}
			desktopMu.Unlock()
			if sig.Name == "org.freedesktop.Notifications.ActionInvoked" && page != "" {
				openCoveyPage(conn, page)
			}
		}
	}()
	desktopBus = conn
	return conn, nil
}

// openCoveyPage shows a page in the running Covey window, or asks the tray to start Covey on it.
func openCoveyPage(conn *dbus.Conn, page string) {
	if nameOwned(conn, appBusName) {
		if conn.Object(appBusName, appBusPath).Call("org.freedesktop.Application.ActivateAction", 0, "open-page",
			[]dbus.Variant{dbus.MakeVariant(page)}, map[string]dbus.Variant{}).Err == nil {
			return
		}
	}
	if nameOwned(conn, trayBusName) {
		_ = conn.Object(trayBusName, trayBusPath).Call(trayBusName+".OpenPage", 0, page).Err
	}
}

// chatPage is the Covey page of an alert's chat: chat:<sending device>|<chat>.
func chatPage(a alerts.Alert) string {
	if a.Chat == "" {
		return ""
	}
	return "chat:" + a.FromID + "|" + a.Chat
}

// needsOwner reports whether an alert waits for the owner (an approval, a question, a loop
// that stopped by itself), which puts the chat on the tray's list.
func needsOwner(kind string) bool {
	return kind == alerts.KindApproval || kind == alerts.KindQuestion || kind == alerts.KindAttention
}

func refreshTray(conn *dbus.Conn) {
	if conn != nil && nameOwned(conn, trayBusName) {
		_ = conn.Object(trayBusName, trayBusPath).Call(trayBusName+".Refresh", 0).Err
	}
}

func desktopAlert(state string, a alerts.Alert) {
	key := ""
	if a.Chat != "" {
		key = a.FromID + "|" + a.Chat
	}
	if a.Kind == alerts.KindClear {
		// Always clear the tray's attention list even if D-Bus notifications are unavailable.
		if key != "" {
			_ = attentionRemove(state, key)
		}
		conn, err := desktopConn()
		if err != nil {
			return
		}
		refreshTray(conn)
		desktopMu.Lock()
		prev := desktopIDs[key]
		desktopMu.Unlock()
		if prev != 0 {
			obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
			_ = obj.Call("org.freedesktop.Notifications.CloseNotification", 0, prev).Err
			desktopMu.Lock()
			delete(desktopIDs, key)
			delete(desktopPages, prev)
			desktopMu.Unlock()
		}
		return
	}
	title, body := alertText(a)
	page := chatPage(a)
	if key != "" {
		if needsOwner(a.Kind) {
			_ = attentionAdd(state, key, attentionEntry{Title: title, Page: page, At: time.Now().UnixMilli()})
		} else {
			// A non-waiting alert (finished/failed/info) supersedes any earlier waiting alert for this chat.
			_ = attentionRemove(state, key)
		}
	}
	conn, err := desktopConn()
	if err != nil {
		return
	}
	if key != "" {
		refreshTray(conn)
	}
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	desktopMu.Lock()
	prev := desktopIDs[key]
	desktopMu.Unlock()
	urgency := byte(1)
	timeout := int32(15000)
	if a.Kind == alerts.KindApproval || a.Kind == alerts.KindQuestion {
		urgency = 2
	}
	var actions []string
	if page != "" {
		actions = []string{"default", "Open"}
	}
	switch {
	case a.Kind == alerts.KindAttention:
		// A looping chat stopped by itself: stays up until dismissed, and the chime repeats.
		urgency, timeout = 2, 0
		go desktopChime(state, 5)
	case a.Kind != alerts.KindInfo:
		go desktopChime(state, 1)
	}
	hints := map[string]dbus.Variant{
		"urgency":        dbus.MakeVariant(urgency),
		"suppress-sound": dbus.MakeVariant(true), // Covey plays its own chime
		"desktop-entry":  dbus.MakeVariant(appBusName),
	}
	var id uint32
	if err := obj.Call("org.freedesktop.Notifications.Notify", 0, "Covey", prev, "covey", title, body,
		actions, hints, timeout).Store(&id); err == nil {
		desktopMu.Lock()
		if key != "" {
			desktopIDs[key] = id
			if len(desktopIDs) > 200 {
				desktopIDs = map[string]uint32{key: id}
			}
		}
		if page != "" {
			desktopPages[id] = page
			if len(desktopPages) > 200 {
				desktopPages = map[uint32]string{id: page}
			}
		}
		desktopMu.Unlock()
	}
}

// desktopChime plays Covey's chime times times (2 s apart), unless a chime is playing.
func desktopChime(state string, times int) {
	if !desktopChiming.TryLock() {
		return
	}
	defer desktopChiming.Unlock()
	path, err := chime.File(filepath.Join(state, "sounds"))
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(times)*3*time.Second)
	defer cancel()
	for i := 0; i < times && ctx.Err() == nil; i++ {
		if i > 0 {
			time.Sleep(2 * time.Second)
		}
		if !playSound(ctx, path) {
			return
		}
	}
}

// playSound plays a WAV through PipeWire, PulseAudio or libcanberra, whichever is installed.
func playSound(ctx context.Context, path string) bool {
	for _, c := range [][]string{{"pw-play", path}, {"paplay", path}, {"canberra-gtk-play", "-f", path, "-d", "Covey"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, c[0], c[1:]...)
		cmd.Stdout, cmd.Stderr = nil, nil
		if cmd.Run() == nil {
			return true
		}
	}
	return false
}

var desktopChiming sync.Mutex
