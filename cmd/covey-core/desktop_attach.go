//go:build !slim || desktop

package main

import (
	"bufio"
	"covey/internal/remotedesk"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Messages written only on the attach stdout.
const (
	msgStatus byte = 64 // viewer statistics
	msgFrame  byte = 65 // a decoded frame is ready in shared memory
)

// frameRenderer decodes video in this process (Linux desktop viewer), so
// only small frame notifications reach the app.
type frameRenderer interface {
	Push([]byte) error
	Frames() <-chan [3]uint32
	Err() error
	Close()
}

// attachLine is one JSON command from the app on stdin.
type attachLine struct {
	T        string `json:"t"` // input | clip | keyframe | decode_ms | pause | resume | bye
	Kind     string `json:"kind,omitempty"`
	X        uint16 `json:"x,omitempty"`
	Y        uint16 `json:"y,omitempty"`
	DX       int16  `json:"dx,omitempty"`
	DY       int16  `json:"dy,omitempty"`
	Button   byte   `json:"button,omitempty"`
	Down     bool   `json:"down,omitempty"`
	Code     uint16 `json:"code,omitempty"`
	ID       byte   `json:"id,omitempty"`
	Action   byte   `json:"action,omitempty"`
	Text     string `json:"text,omitempty"`
	DecodeMs int    `json:"decode_ms,omitempty"`
}

var attachKinds = map[string]byte{
	"move": remotedesk.InPointerMove, "button": remotedesk.InPointerButton, "wheel": remotedesk.InWheel,
	"key": remotedesk.InKey, "text": remotedesk.InText, "touch": remotedesk.InTouch,
	"action": remotedesk.InAction, "rel": remotedesk.InPointerRel,
}

// attachStatus is reported about once a second.
type attachStatus struct {
	FPS      float64 `json:"fps"`
	Kbps     int     `json:"kbps"`
	RTTMs    int     `json:"rtt_ms"`
	Frames   int64   `json:"frames"`
	Bytes    int64   `json:"bytes"`
	DecodeMs int     `json:"decode_ms"`
}

func desktopAttach(conn net.Conn, opts map[string]string, stdin io.Reader, stdout io.Writer) error {
	c := remotedesk.NewConn(conn)
	out := remotedesk.NewSplitConn(nil, stdout)
	if err := c.WriteJSON(remotedesk.MsgHello, remotedesk.Hello{Version: remotedesk.Version, Role: "viewer", Codecs: []string{"h264"}}); err != nil {
		return err
	}
	mode := opts["--mode"]
	if mode == "" {
		mode = "mouse"
	}
	// --audio play: this process plays the sound (Linux); relay: sound
	// packets go to the app on stdout (Android); off: no sound.
	audioMode := opts["--audio"]
	if audioMode == "" {
		audioMode = "off"
	}
	cfg := remotedesk.Config{
		Width: atoiOr(opts["--width"], 0), Height: atoiOr(opts["--height"], 0),
		FPS: atoiOr(opts["--fps"], 60), MaxKbps: atoiOr(opts["--kbps"], 20000), InputMode: mode,
		Audio: audioMode != "off", AudioKbps: atoiOr(opts["--audio-kbps"], 0),
	}
	if err := c.WriteJSON(remotedesk.MsgConfig, cfg); err != nil {
		return err
	}
	var hello remotedesk.Hello
	if err := c.ReadJSON(remotedesk.MsgHello, &hello); err != nil {
		_ = out.WriteJSON(remotedesk.MsgBye, remotedesk.Bye{Reason: err.Error()})
		return err
	}
	var render frameRenderer
	if spec := opts["--render"]; spec != "" {
		r, err := newFrameRenderer(spec)
		if err != nil {
			_ = out.WriteJSON(remotedesk.MsgBye, remotedesk.Bye{Reason: err.Error()})
			return err
		}
		defer r.Close()
		render = r
		go func() {
			for f := range r.Frames() {
				_ = out.WriteJSON(msgFrame, map[string]uint32{"seq": f[0], "width": f[1], "height": f[2]})
			}
		}()
	}
	if err := c.ReadJSON(remotedesk.MsgConfig, &cfg); err != nil {
		return err
	}
	var player *remotedesk.AudioPlayer
	if cfg.Audio && audioMode == "play" {
		if p, err := remotedesk.NewAudioPlayer(); err == nil {
			player = p
			defer p.Close()
		}
	}
	if err := out.WriteJSON(remotedesk.MsgHello, hello); err != nil {
		return err
	}
	if err := out.WriteJSON(remotedesk.MsgConfig, cfg); err != nil {
		return err
	}

	var (
		received, frames atomic.Int64
		decodeMs         atomic.Int64
		rttMs            atomic.Int64
		pingSent         atomic.Int64
		paused           atomic.Bool // the viewer is not in front
		once             sync.Once
		done             = make(chan struct{})
	)
	finish := func() { once.Do(func() { close(done); _ = conn.Close() }) }

	// App commands: input and decoder feedback.
	go func() {
		defer finish()
		sc := bufio.NewScanner(stdin)
		sc.Buffer(make([]byte, 64<<10), 3*remotedesk.MaxClipboard) // clipboard lines are the largest
		for sc.Scan() {
			var l attachLine
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			switch l.T {
			case "input":
				kind, ok := attachKinds[l.Kind]
				if !ok || !hello.Control {
					continue
				}
				e := remotedesk.Event{Kind: kind, X: l.X, Y: l.Y, DX: l.DX, DY: l.DY, Button: l.Button, Down: l.Down,
					Code: l.Code, ID: l.ID, Action: l.Action, Text: l.Text}
				if p := remotedesk.EncodeInput(e); p != nil {
					if err := c.Write(remotedesk.MsgInput, p); err != nil {
						return
					}
				}
			case "clip":
				if hello.Clipboard && len(l.Text) <= remotedesk.MaxClipboard {
					_ = c.Write(remotedesk.MsgClip, []byte(l.Text))
				}
			case "keyframe":
				_ = c.Write(remotedesk.MsgKeyframe, nil)
			case "decode_ms":
				decodeMs.Store(int64(l.DecodeMs))
			case "pause", "resume":
				// The host stops sending; hosts that predate pausing keep sending and the
				// stream is dropped here instead, so nothing reaches the screen or speaker.
				pause := l.T == "pause"
				if paused.Swap(pause) == pause {
					continue
				}
				flag := byte(0)
				if pause {
					flag = 1
				}
				_ = c.Write(remotedesk.MsgPause, []byte{flag})
				if !pause {
					_ = c.Write(remotedesk.MsgKeyframe, nil)
				}
			case "bye":
				_ = c.WriteJSON(remotedesk.MsgBye, remotedesk.Bye{Reason: "viewer closed"})
				return
			}
		}
	}()

	// Feedback for the host's rate control, pings for latency, and status
	// for the app's overlay.
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		var lastFrames, lastBytes int64
		lastAt := time.Now()
		tick := 0
		for {
			select {
			case <-done:
				return
			case now := <-t.C:
				_ = c.WriteJSON(remotedesk.MsgFeedback, remotedesk.Feedback{
					ReceivedBytes: received.Load(), Frames: frames.Load(), DecodeMs: int(decodeMs.Load()),
				})
				tick++
				if tick%2 == 0 {
					pingSent.Store(now.UnixNano())
					var tok [8]byte
					_ = c.Write(remotedesk.MsgPing, tok[:])
					f, b := frames.Load(), received.Load()
					dt := now.Sub(lastAt).Seconds()
					_ = out.WriteJSON(msgStatus, attachStatus{
						FPS: float64(f-lastFrames) / dt, Kbps: int(float64(b-lastBytes) * 8 / 1000 / dt),
						RTTMs: int(rttMs.Load()), Frames: f, Bytes: b, DecodeMs: int(decodeMs.Load()),
					})
					lastFrames, lastBytes, lastAt = f, b, now
				}
			}
		}
	}()

	defer finish()
	for {
		kind, p, err := c.Read()
		if err != nil {
			select {
			case <-done:
				return nil
			default:
			}
			_ = out.WriteJSON(remotedesk.MsgBye, remotedesk.Bye{Reason: "connection to the remote device ended"})
			return err
		}
		switch kind {
		case remotedesk.MsgVideo:
			received.Add(int64(len(p) - 9))
			if paused.Load() {
				continue
			}
			frames.Add(1)
			if render != nil {
				f, err := remotedesk.DecodeVideo(p)
				if err != nil {
					return err
				}
				if err := render.Push(f.Data); err != nil {
					_ = c.Write(remotedesk.MsgKeyframe, nil)
				}
				continue
			}
			if err := out.Write(remotedesk.MsgVideo, p); err != nil {
				return err // the app went away
			}
		case remotedesk.MsgPong:
			if sent := pingSent.Load(); sent > 0 {
				rttMs.Store(time.Since(time.Unix(0, sent)).Milliseconds())
			}
		case remotedesk.MsgPing:
			_ = c.Write(remotedesk.MsgPong, p)
		case remotedesk.MsgConfig:
			_ = out.Write(remotedesk.MsgConfig, p)
		case remotedesk.MsgClip:
			_ = out.Write(remotedesk.MsgClip, p)
		case remotedesk.MsgCursor:
			if !paused.Load() {
				_ = out.Write(remotedesk.MsgCursor, p)
			}
		case remotedesk.MsgAudio:
			received.Add(int64(len(p)))
			if paused.Load() {
				continue
			}
			if player != nil {
				if pkt, err := remotedesk.DecodeAudio(p); err == nil {
					player.Push(pkt)
				}
			} else if audioMode == "relay" {
				_ = out.Write(remotedesk.MsgAudio, p)
			}
		case remotedesk.MsgBye:
			_ = out.Write(remotedesk.MsgBye, p)
			var bye remotedesk.Bye
			_ = json.Unmarshal(p, &bye)
			return errors.New(bye.Reason)
		}
	}
}
