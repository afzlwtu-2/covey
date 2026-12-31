//go:build !slim || actions || agents || mcp

// `covey ring`: rings, notifies or vibrates a paired device (to find it or get attention), and plays such requests from paired devices on this one.
package main

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"strings"
	"time"

	"covey/internal/ring"
	"covey/internal/storage"
)

const ringUsage = `ring PEER [ring|notify|vibrate|speak|stop] [MESSAGE]
  ring     alarm sound at full volume (even when silent) and vibration, until stopped or a minute passes
  notify   a notification with the device's normal sound
  vibrate  a few seconds of vibration and a silent notification
  speak    read MESSAGE aloud where Read aloud is on (else a quiet notification)
  stop     silence a ring this device started`

// ringCommand sends one ring request. A dozing phone is woken through its relay's push wake,
// so this waits a little longer than the Agents tab does.
func ringCommand(s *storage.Store, state string, a []string, dial alertPeerDialer) error {
	if len(a) < 2 || len(a) > 4 {
		return errors.New(ringUsage)
	}
	req := ring.Request{Mode: ring.ModeRing}
	if len(a) >= 3 {
		req.Mode = a[2]
	}
	if len(a) == 4 {
		req.Message = a[3]
	}
	req, err := req.Normalize()
	if err != nil {
		return err
	}
	peer, err := s.Peer(a[1])
	if err != nil || peer.Status != "paired" {
		return errors.New("paired device not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	peerEndpoint = agentEndpoint(state)
	started := time.Now()
	var res map[string]any
	if err := peerJSON(ctx, dial, peer.ID, http.MethodPost, ring.Path, req, &res); err != nil {
		var pe *peerAPIError
		if errors.As(err, &pe) {
			switch {
			case pe.Status == http.StatusNotFound:
				return errors.New("Covey on " + peer.Name + " is too old to ring; update it first.")
			case pe.Code == "ring_not_allowed":
				return errors.New(peer.Name + " does not let this device send it text, so it cannot be rung. Turn on Send text for this device there.")
			}
		}
		return err
	}
	if res == nil {
		res = map[string]any{}
	}
	res["peer"], res["name"], res["ms"] = peer.ID, peer.Name, time.Since(started).Milliseconds()
	return output(res)
}

// receiveRing plays a request from a paired device. Android's app watches the inbox
// (DeviceRing.kt); Linux desktops show a notification and play a sound here.
func receiveRing(state string) func(context.Context, ring.Event) error {
	return func(_ context.Context, e ring.Event) error {
		if runtime.GOOS == "android" {
			_, err := ring.Receive(state, e)
			return err
		}
		go desktopRing(e)
		return nil
	}
}

// ringText is the notification title and body for an event.
func ringText(e ring.Event) (string, string) {
	from := strings.TrimSpace(e.From)
	if from == "" {
		from = "A paired device"
	}
	title := from + " is looking for this device"
	switch e.Mode {
	case ring.ModeNotify:
		title = from + " wants your attention"
	case ring.ModeVibrate:
		title = from + " sent a buzz"
	case ring.ModeSpeak:
		title = "Agent on " + from
	}
	return title, e.Message
}
