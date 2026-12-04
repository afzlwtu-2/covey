// Package remotedesk implements covey-rd/1, Covey's remote desktop
// protocol. A paired peer upgrades an mTLS agent request (POST /v1/desktop)
// into a framed stream: the host sends low-latency H.264 access units only
// when the screen changes, the viewer sends input and delivery feedback, and
// the host adapts bitrate and drops stale frames so latency stays bounded.
package remotedesk

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	// Version is the wire protocol name sent in Hello messages.
	Version = "covey-rd/1"
	// Feature is advertised in the agent's feature registry.
	Feature = "remote-desktop-v1"
	// OffFeature tells viewers that this phone can share its screen once its owner turns on
	// Settings → Screen sharing (or opens Covey after a restart), so the viewer can say why
	// Remote desktop is unavailable instead of only greying it out.
	OffFeature = "remote-desktop-off-v1"
	// Upgrade is the HTTP Upgrade token for POST /v1/desktop.
	Upgrade = "covey-desktop"

	headerSize = 5
	// MaxPayload bounds one message; a 4K keyframe at high quality fits.
	MaxPayload = 8 << 20
)

// Message types. JSON payloads are used for rare control messages and
// compact binary payloads for the video and input hot paths.
const (
	MsgHello    byte = 1  // JSON Hello, both directions
	MsgConfig   byte = 2  // JSON Config: requested (viewer) or effective (host)
	MsgVideo    byte = 3  // binary video access unit, host to viewer
	MsgInput    byte = 4  // binary input event, viewer to host
	MsgFeedback byte = 5  // JSON Feedback, viewer to host
	MsgKeyframe byte = 6  // empty: viewer asks for a keyframe
	MsgClip     byte = 7  // UTF-8 clipboard text, both directions
	MsgPing     byte = 8  // 8-byte token
	MsgPong     byte = 9  // echoes the ping token
	MsgBye      byte = 10 // JSON Bye, either side, then close
	MsgCursor   byte = 11 // JSON Cursor, host → viewer (pointer drawn by the viewer)
	MsgAudio    byte = 12 // host → viewer: 8-byte PTS (µs), one Opus packet (48 kHz stereo, 20 ms)
	// MsgPause is viewer → host, one byte: 1 while the viewer's screen is not in front, 0 when it
	// is again. A paused host sends no video, sound or pointer updates (clipboard, pings and bye
	// still flow) and resumes at a fresh keyframe. Hosts that predate it ignore it.
	MsgPause byte = 13
)

// Hello describes one side's capabilities.
type Hello struct {
	Version string   `json:"version"`
	Role    string   `json:"role"` // host | viewer
	OS      string   `json:"os,omitempty"`
	Backend string   `json:"backend,omitempty"`
	Codecs  []string `json:"codecs"`
	// Host only.
	ScreenWidth  int      `json:"screen_width,omitempty"`
	ScreenHeight int      `json:"screen_height,omitempty"`
	Control      bool     `json:"control,omitempty"`      // viewer may send input
	Inputs       []string `json:"inputs,omitempty"`       // pointer, keyboard, touch, actions, text
	LocalCursor  bool     `json:"local_cursor,omitempty"` // the video has no pointer; draw one
	Clipboard    bool     `json:"clipboard,omitempty"`    // text clipboard sync (control only)
	Audio        bool     `json:"audio,omitempty"`        // the host sends Opus audio
	Message      string   `json:"message,omitempty"`
}

// Config is the viewer's request and the host's effective stream settings.
type Config struct {
	Codec      string `json:"codec"`
	Width      int    `json:"width"`  // encoded size; 0 keeps the screen size
	Height     int    `json:"height"` // aspect is preserved by the host
	FPS        int    `json:"fps"`
	MaxKbps    int    `json:"max_kbps"`
	Kbps       int    `json:"kbps,omitempty"` // host: current target
	InputMode  string `json:"input_mode"`     // mouse | touch | view
	Encoder    string `json:"encoder,omitempty"`
	Monitor    string `json:"monitor,omitempty"`
	ShowCursor bool   `json:"show_cursor"`
	// Audio asks for the host's sound (viewer) or confirms it is sent
	// (host). Opus with silence suppression: about nothing when quiet.
	Audio     bool `json:"audio,omitempty"`
	AudioKbps int  `json:"audio_kbps,omitempty"`
}

// Feedback is sent by the viewer about twice a second.
type Feedback struct {
	ReceivedBytes int64 `json:"received_bytes"`
	Frames        int64 `json:"frames"`
	LastPTS       int64 `json:"last_pts"`
	DecodeMs      int   `json:"decode_ms"` // viewer decode+render queue latency
	Dropped       int64 `json:"dropped"`
}

// AudioPacket is one encoded Opus frame.
type AudioPacket struct {
	PTS  int64 // microseconds on the host's clock
	Data []byte
}

// EncodeAudio frames an audio packet for MsgAudio.
func EncodeAudio(p AudioPacket) []byte {
	b := make([]byte, 8+len(p.Data))
	binary.BigEndian.PutUint64(b, uint64(p.PTS))
	copy(b[8:], p.Data)
	return b
}

// DecodeAudio parses a MsgAudio payload.
func DecodeAudio(b []byte) (AudioPacket, error) {
	if len(b) < 9 {
		return AudioPacket{}, errors.New("short audio packet")
	}
	return AudioPacket{PTS: int64(binary.BigEndian.Uint64(b)), Data: b[8:]}, nil
}

// Cursor reports the host pointer for viewers to draw, like a hardware
// cursor: the video carries no pointer and moving it costs a few bytes.
// X and Y place the image's top-left corner in screen pixels, so no
// hotspot is needed. PNG is sent only when the shape changes; Serial
// names the current shape.
type Cursor struct {
	Visible bool   `json:"visible"`
	X       int32  `json:"x"`
	Y       int32  `json:"y"`
	ScreenW int    `json:"sw"`
	ScreenH int    `json:"sh"`
	Serial  uint32 `json:"serial"`
	PNG     []byte `json:"png,omitempty"`
}

// Bye ends a session with a reason shown to the user.
type Bye struct {
	Reason string `json:"reason"`
}

// Frame is one encoded access unit.
type Frame struct {
	Key  bool
	PTS  int64 // microseconds on the host's monotonic clock
	Data []byte
}

// Conn reads and writes framed messages. Writes are serialized so the
// video sender and control replies can share it.
type Conn struct {
	r  *bufio.Reader
	w  io.Writer
	mu sync.Mutex
}

func NewConn(rw io.ReadWriter) *Conn {
	return &Conn{r: bufio.NewReaderSize(rw, 64<<10), w: rw}
}

// NewSplitConn uses a separate reader and writer, as with a stdio proxy.
func NewSplitConn(r io.Reader, w io.Writer) *Conn {
	return &Conn{r: bufio.NewReaderSize(r, 64<<10), w: w}
}

func (c *Conn) Write(kind byte, payload []byte) error {
	if len(payload) > MaxPayload {
		return fmt.Errorf("remote desktop message too large: %d bytes", len(payload))
	}
	var h [headerSize]byte
	h[0] = kind
	binary.BigEndian.PutUint32(h[1:], uint32(len(payload)))
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.w.Write(h[:]); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := c.w.Write(payload)
	return err
}

func (c *Conn) WriteJSON(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Write(kind, b)
}

// Read returns the next message. The payload is newly allocated.
func (c *Conn) Read() (byte, []byte, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(c.r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > MaxPayload {
		return 0, nil, fmt.Errorf("remote desktop message too large: %d bytes", n)
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(c.r, p); err != nil {
		return 0, nil, err
	}
	return h[0], p, nil
}

// ReadJSON reads one message and requires the given type.
func (c *Conn) ReadJSON(kind byte, v any) error {
	got, p, err := c.Read()
	if err != nil {
		return err
	}
	if got == MsgBye {
		var bye Bye
		_ = json.Unmarshal(p, &bye)
		return &ByeError{Reason: bye.Reason}
	}
	if got != kind {
		return fmt.Errorf("remote desktop: expected message %d, got %d", kind, got)
	}
	return json.Unmarshal(p, v)
}

// ByeError reports that the other side ended the session.
type ByeError struct{ Reason string }

func (e *ByeError) Error() string {
	if e.Reason == "" {
		return "remote desktop session ended"
	}
	return e.Reason
}

// Video payload: flags (bit 0 keyframe), PTS int64 µs, then Annex-B data.
func EncodeVideo(f Frame) []byte {
	p := make([]byte, 9+len(f.Data))
	if f.Key {
		p[0] = 1
	}
	binary.BigEndian.PutUint64(p[1:9], uint64(f.PTS))
	copy(p[9:], f.Data)
	return p
}

func DecodeVideo(p []byte) (Frame, error) {
	if len(p) < 9 {
		return Frame{}, errors.New("short video message")
	}
	return Frame{Key: p[0]&1 != 0, PTS: int64(binary.BigEndian.Uint64(p[1:9])), Data: p[9:]}, nil
}
