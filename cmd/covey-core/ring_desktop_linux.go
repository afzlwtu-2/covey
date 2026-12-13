//go:build linux && !android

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

func desktopRing(e ring.Event) {
	desktopRinging.Lock()
	if desktopRinging.stop != nil {
		desktopRinging.stop()
		desktopRinging.stop = nil
	}
	prev := desktopRinging.notify
	desktopRinging.Unlock()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return
	}
	defer conn.Close()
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
	if e.Mode == ring.ModeRing {
		urgency, timeout = 2, 0
	}
	var id uint32
	_ = obj.Call("org.freedesktop.Notifications.Notify", 0, "Covey", prev, "covey", title, body,
		[]string{}, map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}, timeout).Store(&id)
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
	defer cancel()
	if sound == "" {
		return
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
