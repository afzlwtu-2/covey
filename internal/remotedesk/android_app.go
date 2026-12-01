//go:build android

package remotedesk

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
)

// The Android app captures the screen (MediaProjection + MediaCodec) and
// injects input (Root/Shizuku InputManager helper or the accessibility
// service). The agent reaches it over an abstract local socket that only
// accepts this app's UID, using the same db-rd/1 framing.
const androidHostSocket = "@devicebridge-desktop-host"

func init() {
	Register(BackendSpec{
		ID:       "android-app-v1",
		Priority: 100,
		Available: func() error {
			c, err := net.DialTimeout("unix", androidHostSocket, 300*time.Millisecond)
			if err != nil {
				return errors.New("screen sharing is turned off on this phone")
			}
			_ = c.Close()
			return nil
		},
		New: func() Backend { return androidApp{} },
	})
}

type androidApp struct{}

func (androidApp) ID() string { return "android-app-v1" }

func (androidApp) Open(ctx context.Context, cfg Config) (Source, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", androidHostSocket)
	if err != nil {
		return nil, errors.New("screen sharing is turned off on this phone")
	}
	c := NewConn(conn)
	if err := c.WriteJSON(MsgConfig, map[string]int{
		"width": cfg.Width, "height": cfg.Height, "fps": cfg.FPS, "kbps": cfg.Kbps,
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// The phone may wait for its owner to allow capture.
	_ = conn.SetReadDeadline(time.Now().Add(100 * time.Second))
	var hello struct {
		Width     int      `json:"screen_width"`
		Height    int      `json:"screen_height"`
		Encoder   string   `json:"encoder"`
		Inputs    []string `json:"inputs"`
		Clipboard bool     `json:"clipboard"`
	}
	if err := c.ReadJSON(MsgHello, &hello); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	s := &androidSource{conn: conn, c: c, frames: make(chan Frame, 4), clips: make(chan string, 4),
		info: SourceInfo{Width: hello.Width, Height: hello.Height, Encoder: hello.Encoder, Inputs: hello.Inputs}}
	go s.read()
	if hello.Clipboard {
		return &androidClipSource{s}, nil
	}
	return s, nil
}

type androidSource struct {
	conn   net.Conn
	c      *Conn
	info   SourceInfo
	frames chan Frame
	clips  chan string
	mu     sync.Mutex
	err    error
	once   sync.Once
}

func (s *androidSource) read() {
	defer close(s.frames)
	defer close(s.clips)
	for {
		kind, p, err := s.c.Read()
		if err != nil {
			s.setErr(nil)
			return
		}
		switch kind {
		case MsgVideo:
			f, err := DecodeVideo(p)
			if err == nil {
				s.frames <- f
			}
		case MsgClip:
			if len(p) <= MaxClipboard {
				select {
				case s.clips <- string(p):
				default:
				}
			}
		case MsgBye:
			var bye Bye
			_ = json.Unmarshal(p, &bye)
			s.setErr(errors.New(bye.Reason))
			return
		}
	}
}

func (s *androidSource) setErr(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *androidSource) Info() SourceInfo     { return s.info }
func (s *androidSource) Frames() <-chan Frame { return s.frames }
func (s *androidSource) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *androidSource) SetBitrate(kbps int) {
	_ = s.c.WriteJSON(MsgConfig, map[string]int{"kbps": kbps})
}

func (s *androidSource) RequestKeyframe() { _ = s.c.Write(MsgKeyframe, nil) }

func (s *androidSource) Inject(e Event) error {
	if len(s.info.Inputs) == 0 {
		return ErrInputUnsupported
	}
	return s.c.Write(MsgInput, EncodeInput(e))
}

func (s *androidSource) Close() error {
	s.once.Do(func() {
		_ = s.c.WriteJSON(MsgBye, Bye{Reason: "viewer closed"})
		_ = s.conn.Close()
	})
	return nil
}

// androidClipSource shares the phone clipboard: the app sends changes it
// can see (Android limits background reads) and applies the viewer's text.
type androidClipSource struct{ *androidSource }

func (s *androidClipSource) ClipboardChanges() <-chan string { return s.clips }
func (s *androidClipSource) SetClipboard(text string) error {
	return s.c.Write(MsgClip, []byte(text))
}
