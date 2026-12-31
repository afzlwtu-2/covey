//go:build linux && !android && (!slim || actions || agents || mcp)

// Plays a ring from a paired device on a Linux desktop: a notification, and for "ring" the alarm sound repeated until stopped or a minute passes.
package main

import (
	"context"
	"os/exec"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"covey/internal/ring"
)

var desktopRinging struct {
	sync.Mutex
	stop   context.CancelFunc
	notify uint32
}

// stopDesktopRingByNotif stops an active Find/ring alarm when its desktop notification is
// dismissed or clicked.
func stopDesktopRingByNotif(id uint32) bool {
	desktopRinging.Lock()
	if id == 0 || desktopRinging.notify != id {
		desktopRinging.Unlock()
		return false
	}
	stop := desktopRinging.stop
	desktopRinging.stop = nil
	desktopRinging.notify = 0
	desktopRinging.Unlock()
	if stop != nil {
		stop()
	}
	return true
}

func desktopRing(e ring.Event) {
	desktopRinging.Lock()
	if desktopRinging.stop != nil {
		desktopRinging.stop()
		desktopRinging.stop = nil
	}
	prev := desktopRinging.notify
	desktopRinging.notify = 0
	desktopRinging.Unlock()
	conn, err := desktopConn()
	if err != nil {
		return
	}
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	if e.Mode == ring.ModeStop {
		if prev != 0 {
			_ = obj.Call("org.freedesktop.Notifications.CloseNotification", 0, prev).Err
		}
		return
	}
	title, body := ringText(e)
	spoken := e.Mode == ring.ModeSpeak && speakDesktop(e.Message)
	urgency := byte(1)
	timeout := int32(15000)
	var actions []string
	if e.Mode == ring.ModeRing {
		urgency, timeout = 2, 0
		actions = []string{"stop", "Stop"}
	}
	var id uint32
	_ = obj.Call("org.freedesktop.Notifications.Notify", 0, "Covey", prev, "covey", title, body,
		actions, map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}, timeout).Store(&id)
	sound := "message-new-instant"
	if e.Mode == ring.ModeRing {
		sound = "alarm-clock-elapsed"
	} else if e.Mode == ring.ModeVibrate || spoken {
		sound = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	desktopRinging.Lock()
	desktopRinging.stop, desktopRinging.notify = cancel, id
	desktopRinging.Unlock()
	defer func() {
		cancel()
		desktopRinging.Lock()
		if desktopRinging.notify == id {
			desktopRinging.stop = nil
		}
		desktopRinging.Unlock()
	}()
	if sound == "" {
		return
	}
	if e.Mode == ring.ModeRing {
		go watchDesktopKeyPress(ctx, func() {
			cancel()
			if id != 0 {
				_ = obj.Call("org.freedesktop.Notifications.CloseNotification", 0, id).Err
			}
		})
	}
	for {
		if exec.CommandContext(ctx, "canberra-gtk-play", "--id", sound, "--description", "Covey").Run() != nil {
			return // no player, or stopped
		}
		if e.Mode != ring.ModeRing || ctx.Err() != nil {
			return
		}
	}
}

// speakDesktop reads text aloud with the desktop's speech tool (speech-dispatcher's spd-say,
// or espeak-ng), in the background. False when neither is installed.
func speakDesktop(text string) bool {
	for _, tool := range [][]string{{"spd-say", "--wait", "--"}, {"espeak-ng", "--"}} {
		if p, err := exec.LookPath(tool[0]); err == nil {
			cmd := exec.Command(p, append(tool[1:], text)...)
			if cmd.Start() != nil {
				continue
			}
			go func() { _ = cmd.Wait() }()
			return true
		}
	}
	return false
}
