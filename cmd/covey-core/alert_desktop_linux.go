//go:build linux && !android && (!slim || actions || agents || mcp)

// Shows an alert from a paired device or a local agent chat as a Linux desktop notification: one per chat, replaced by its newer alerts and closed when the chat was answered elsewhere. Alerts that need the owner play Covey's chime, open the chat when clicked and put the chat on the tray's "needs you" list (STATE/alerts/attention.json) until it is answered.
package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"covey/internal/alerts"
	"covey/internal/chime"
)

type desktopNotif struct {
	state string
	key   string
	page  string
	kind  string
}

var (
	desktopMu          sync.Mutex
	desktopIDs         = map[string]uint32{}       // chat → the notification showing it
	desktopNotifs      = map[uint32]desktopNotif{} // notification → metadata for close/click
	desktopBus         *dbus.Conn                  // kept open so clicks and closes arrive
	desktopChimeCancel context.CancelFunc
	desktopChimeSeq    uint64
	desktopPlaySound   = playSound
	desktopChimeAsync  = func(state string, times int, onKeyStop func()) { go desktopChime(state, times, onKeyStop) }
)

// stopDesktopChime cancels any repeating alert chime immediately.
func stopDesktopChime() {
	desktopMu.Lock()
	desktopChimeSeq++
	cancel := desktopChimeCancel
	desktopChimeCancel = nil
	desktopMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// handleDesktopNotifSignal handles Freedesktop Notifications ActionInvoked and
// NotificationClosed signals so dismissing or clicking a notification stops any active
// alarm/chime immediately and clears the tray's attention badge.
func handleDesktopNotifSignal(conn *dbus.Conn, sigName string, id uint32, reason uint32, action string) {
	if stopDesktopRingByNotif(id) {
		return
	}
	desktopMu.Lock()
	meta, ok := desktopNotifs[id]
	if sigName == "org.freedesktop.Notifications.NotificationClosed" {
		delete(desktopNotifs, id)
		if ok && meta.key != "" && desktopIDs[meta.key] == id {
			delete(desktopIDs, meta.key)
		}
	}
	desktopMu.Unlock()
	if !ok {
		return
	}
	switch sigName {
	case "org.freedesktop.Notifications.NotificationClosed":
		// Reason 1 = passive timeout expiry on an ordinary notification: keep waiting badge
		// for unanswered questions/approvals, but always clear persistent attention alarms or
		// any user-dismissed / closed notification (reason 2, 3, 4).
		if reason == 1 && meta.kind != alerts.KindAttention {
			return
		}
		stopDesktopChime()
		if meta.key != "" && meta.state != "" {
			_ = attentionRemove(meta.state, meta.key)
			refreshTray(conn)
		}
	case "org.freedesktop.Notifications.ActionInvoked":
		stopDesktopChime()
		if meta.key != "" && meta.state != "" {
			_ = attentionRemove(meta.state, meta.key)
			refreshTray(conn)
		}
		if action != "dismiss" && meta.page != "" && conn != nil {
			openCoveyPage(conn, meta.page)
		}
	}
}

// desktopConn is the session bus connection notifications go out on, listening for clicks and closes.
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
	signals := make(chan *dbus.Signal, 32)
	conn.Signal(signals)
	go func() {
		for sig := range signals {
			if len(sig.Body) < 2 {
				continue
			}
			id, _ := sig.Body[0].(uint32)
			var reason uint32
			var action string
			switch sig.Name {
			case "org.freedesktop.Notifications.NotificationClosed":
				reason, _ = sig.Body[1].(uint32)
			case "org.freedesktop.Notifications.ActionInvoked":
				action, _ = sig.Body[1].(string)
			default:
				continue
			}
			handleDesktopNotifSignal(conn, sig.Name, id, reason, action)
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
		stopDesktopChime()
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
			delete(desktopNotifs, prev)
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
	var obj dbus.BusObject
	var id uint32
	if err == nil {
		if key != "" {
			refreshTray(conn)
		}
		obj = conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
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
		if a.Kind == alerts.KindAttention {
			urgency, timeout = 2, 0
			actions = append(actions, "dismiss", "Dismiss")
		}
		hints := map[string]dbus.Variant{
			"urgency":        dbus.MakeVariant(urgency),
			"suppress-sound": dbus.MakeVariant(true), // Covey plays its own chime
			"desktop-entry":  dbus.MakeVariant(appBusName),
		}
		if err := obj.Call("org.freedesktop.Notifications.Notify", 0, "Covey", prev, "covey", title, body,
			actions, hints, timeout).Store(&id); err == nil {
			desktopMu.Lock()
			if key != "" {
				desktopIDs[key] = id
				if len(desktopIDs) > 200 {
					desktopIDs = map[string]uint32{key: id}
				}
			}
			desktopNotifs[id] = desktopNotif{state: state, key: key, page: page, kind: a.Kind}
			if len(desktopNotifs) > 200 {
				desktopNotifs = map[uint32]desktopNotif{id: {state: state, key: key, page: page, kind: a.Kind}}
			}
			desktopMu.Unlock()
		}
	}
	switch {
	case a.Kind == alerts.KindAttention:
		// A PIN prompt or stopped loop: repeats until dismissed, clicked, or a keyboard key is pressed.
		notifID := id
		desktopChimeAsync(state, 5, func() {
			if key != "" {
				_ = attentionRemove(state, key)
				if conn != nil {
					refreshTray(conn)
				}
			}
			if notifID != 0 && obj != nil {
				_ = obj.Call("org.freedesktop.Notifications.CloseNotification", 0, notifID).Err
			}
		})
	case a.Kind != alerts.KindInfo:
		desktopChimeAsync(state, 1, nil)
	}
}

// desktopChimeOnce plays Covey's chime once without a notification.
func desktopChimeOnce(state string) { desktopChimeAsync(state, 1, nil) }

// desktopChime plays Covey's chime times times (2 s apart), stopping immediately when cancelled
// (notification dismissed/clicked, KindClear, or a hardware keyboard key press when repeating).
func desktopChime(state string, times int, onKeyStop func()) {
	desktopMu.Lock()
	desktopChimeSeq++
	seq := desktopChimeSeq
	prev := desktopChimeCancel
	desktopChimeCancel = nil
	desktopMu.Unlock()
	if prev != nil {
		prev()
	}
	desktopChiming.Lock()
	defer desktopChiming.Unlock()
	desktopMu.Lock()
	if desktopChimeSeq != seq {
		desktopMu.Unlock()
		return
	}
	path, err := chime.File(filepath.Join(state, "sounds"))
	if err != nil {
		desktopMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(times)*4*time.Second)
	desktopChimeCancel = cancel
	desktopMu.Unlock()
	defer func() {
		cancel()
		desktopMu.Lock()
		if desktopChimeSeq == seq {
			desktopChimeCancel = nil
		}
		desktopMu.Unlock()
	}()
	for i := 0; i < times && ctx.Err() == nil; i++ {
		if i == 1 {
			// Start watching keypresses only after the first chime has finished, so typing
			// right as the alert arrives cannot cut off the initial beep.
			go watchDesktopKeyPress(ctx, func() {
				cancel()
				if onKeyStop != nil {
					onKeyStop()
				}
			})
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		if !desktopPlaySound(ctx, path) {
			return
		}
	}
}

// parseKeyboardInterruptCount sums hardware keyboard IRQ counts from Linux /proc/interrupts
// (i8042 laptop keyboard controller and USB/HID keyboard lines).
func parseKeyboardInterruptCount(data []byte) (uint64, bool) {
	var total uint64
	var found bool
	for _, raw := range bytes.Split(data, []byte{'\n'}) {
		line := strings.ToLower(string(raw))
		if !strings.Contains(line, "i8042") && !strings.Contains(line, "kbd") && !strings.Contains(line, "keyboard") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		for _, f := range fields {
			n, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				break
			}
			total += n
			found = true
		}
	}
	return total, found
}

// watchDesktopKeyPress invokes onPress once as soon as a hardware keyboard key is pressed on
// the laptop while ctx is active (unprivileged, works across Wayland/COSMIC/Hyprland/X11).
func watchDesktopKeyPress(ctx context.Context, onPress func()) {
	// Short grace so a key being released right as the alert triggers doesn't silence it prematurely.
	select {
	case <-ctx.Done():
		return
	case <-time.After(350 * time.Millisecond):
	}
	raw, err := os.ReadFile("/proc/interrupts")
	if err != nil {
		return
	}
	base, ok := parseKeyboardInterruptCount(raw)
	if !ok {
		return
	}
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			raw, err := os.ReadFile("/proc/interrupts")
			if err != nil {
				return
			}
			if cur, ok := parseKeyboardInterruptCount(raw); ok && cur > base {
				onPress()
				return
			}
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
		if ctx.Err() != nil {
			return false
		}
	}
	return false
}

var desktopChiming sync.Mutex

func alertText(a alerts.Alert) (string, string) {
	title := a.Title
	if a.From != "" {
		title += " · " + a.From
	}
	return title, a.Body
}
