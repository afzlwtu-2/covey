package remotedesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

// StateDir is where backends keep state such as the Wayland portal restore
// token. The agent sets it to its state directory.
var StateDir string

// ErrInputUnsupported is returned by sources that cannot inject an event.
var ErrInputUnsupported = errors.New("this host cannot inject that input")

// SourceInfo describes an opened capture.
type SourceInfo struct {
	Width, Height int      // screen size in pixels
	Encoder       string   // e.g. vah264lpenc, mediacodec, openh264enc
	Inputs        []string // supported input groups
	LocalCursor   bool     // the stream has no pointer; viewers draw their own
}

// Source is one running capture and encoder for a session.
type Source interface {
	Info() SourceInfo
	// Frames delivers encoded access units and is closed when capture ends.
	Frames() <-chan Frame
	// Err reports why Frames closed.
	Err() error
	SetBitrate(kbps int)
	RequestKeyframe()
	Inject(Event) error
	Close() error
}

// ClipboardSource is implemented by sources whose host clipboard can be
// shared. Changes carry UTF-8 text made on the host after the session
// started; SetClipboard replaces the host's clipboard text.
type ClipboardSource interface {
	ClipboardChanges() <-chan string
	SetClipboard(text string) error
}

// CursorSource is implemented by sources that report the host pointer
// separately from the video.
type CursorSource interface {
	CursorUpdates() <-chan Cursor
}

// AudioSource is implemented by sources that can send the host's sound;
// AudioPackets is nil when audio is off or unavailable.
type AudioSource interface {
	AudioPackets() <-chan AudioPacket
}

// MaxClipboard bounds clipboard text in either direction.
const MaxClipboard = 1 << 20

// Backend opens screen captures on this host.
type Backend interface {
	ID() string
	Open(ctx context.Context, cfg Config) (Source, error)
}

// BackendSpec registers a backend in the versioned registry.
type BackendSpec struct {
	ID        string // versioned, e.g. wayland-portal-v1
	Priority  int    // higher is preferred
	Available func() error
	New       func() Backend
}

var (
	registryMu sync.Mutex
	registry   = map[string]BackendSpec{}
)

// Register adds a backend. Platform files call it from init.
func Register(spec BackendSpec) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[spec.ID] = spec
}

// Backends lists registered backends by preference with availability.
func Backends() []BackendStatus {
	registryMu.Lock()
	specs := make([]BackendSpec, 0, len(registry))
	for _, s := range registry {
		specs = append(specs, s)
	}
	registryMu.Unlock()
	sort.Slice(specs, func(i, j int) bool { return specs[i].Priority > specs[j].Priority })
	out := make([]BackendStatus, 0, len(specs))
	for _, s := range specs {
		st := BackendStatus{ID: s.ID, Available: true}
		if s.Available != nil {
			if err := s.Available(); err != nil {
				st.Available, st.Reason = false, err.Error()
			}
		}
		out = append(out, st)
	}
	return out
}

type BackendStatus struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// Pick returns the preferred available backend, or the named one.
func Pick(id string) (Backend, error) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if id != "" {
		s, ok := registry[id]
		if !ok {
			return nil, fmt.Errorf("unknown remote desktop backend %q", id)
		}
		if s.Available != nil {
			if err := s.Available(); err != nil {
				return nil, err
			}
		}
		return s.New(), nil
	}
	var best *BackendSpec
	var reasons []string
	for _, s := range registry {
		if s.ID == "test-pattern-v1" {
			continue // only on request
		}
		if s.Available != nil {
			if err := s.Available(); err != nil {
				reasons = append(reasons, s.ID+": "+err.Error())
				continue
			}
		}
		if best == nil || s.Priority > best.Priority {
			s := s
			best = &s
		}
	}
	if best == nil {
		sort.Strings(reasons)
		return nil, fmt.Errorf("no screen capture is available on this device %v", reasons)
	}
	return best.New(), nil
}

// HostOptions configures one hosted session.
type HostOptions struct {
	Backend Backend
	Control bool // viewer may send input
	Logf    func(format string, args ...any)
}

const (
	minKbps       = 300
	defaultMaxKbp = 20000
	startKbps     = 6000
	maxQueue      = 3 // frames waiting to be written before we drop
)

// Sanitize clamps a viewer's request to safe values.
func Sanitize(c Config, control bool) Config {
	if c.Codec == "" {
		c.Codec = "h264"
	}
	if c.FPS <= 0 {
		c.FPS = 60
	}
	c.FPS = clamp(c.FPS, 1, 120)
	if c.MaxKbps <= 0 {
		c.MaxKbps = defaultMaxKbp
	}
	c.MaxKbps = clamp(c.MaxKbps, minKbps, 200000)
	c.Width = clamp(c.Width, 0, 7680)
	c.Height = clamp(c.Height, 0, 4320)
	c.Width -= c.Width % 2
	c.Height -= c.Height % 2
	switch c.InputMode {
	case "mouse", "touch":
	default:
		c.InputMode = "view"
	}
	if !control {
		c.InputMode = "view"
	}
	if c.Audio {
		if c.AudioKbps == 0 {
			c.AudioKbps = 64
		}
		c.AudioKbps = clamp(c.AudioKbps, 16, 128)
	} else {
		c.AudioKbps = 0
	}
	return c
}

// Serve runs the host side of a session on conn until either side ends it.
func Serve(ctx context.Context, conn *Conn, opts HostOptions) error {
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var hello Hello
	if err := conn.ReadJSON(MsgHello, &hello); err != nil {
		return err
	}
	if hello.Version != Version {
		_ = conn.WriteJSON(MsgBye, Bye{Reason: "unsupported remote desktop version " + hello.Version})
		return errors.New("unsupported viewer version")
	}
	if !contains(hello.Codecs, "h264") {
		_ = conn.WriteJSON(MsgBye, Bye{Reason: "the viewer has no H.264 decoder"})
		return errors.New("no common codec")
	}
	var cfg Config
	if err := conn.ReadJSON(MsgConfig, &cfg); err != nil {
		return err
	}
	cfg = Sanitize(cfg, opts.Control)
	cfg.Codec = "h264"
	cfg.Kbps = min(startKbps, cfg.MaxKbps)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	src, err := opts.Backend.Open(ctx, cfg)
	if err != nil {
		_ = conn.WriteJSON(MsgBye, Bye{Reason: err.Error()})
		return err
	}
	defer src.Close()
	info := src.Info()
	cfg.Encoder = info.Encoder
	// Control needs at least one working input path on this host.
	control := opts.Control && cfg.InputMode != "view" && len(info.Inputs) > 0
	if !control {
		cfg.InputMode = "view"
	}
	// Clipboards often hold secrets: share them only with viewers that may
	// also control this device.
	clip, _ := src.(ClipboardSource)
	if !control || (clip != nil && clip.ClipboardChanges() == nil) {
		clip = nil
	}
	// Sound is part of what a viewer sees and hears, so view-only viewers
	// get it too when they asked.
	var audio <-chan AudioPacket
	if as, ok := src.(AudioSource); ok && cfg.Audio {
		audio = as.AudioPackets()
	}
	cfg.Audio = audio != nil
	if !cfg.Audio {
		cfg.AudioKbps = 0
	}
	if err := conn.WriteJSON(MsgHello, Hello{
		Version: Version, Role: "host", OS: runtime.GOOS, Backend: opts.Backend.ID(), Codecs: []string{"h264"},
		ScreenWidth: info.Width, ScreenHeight: info.Height, Control: control,
		Inputs: info.Inputs, LocalCursor: info.LocalCursor, Clipboard: clip != nil, Audio: audio != nil,
	}); err != nil {
		return err
	}
	if err := conn.WriteJSON(MsgConfig, cfg); err != nil {
		return err
	}
	src.SetBitrate(cfg.Kbps)
	logf("remote desktop: %s %dx%d via %s, %d kbps", opts.Backend.ID(), info.Width, info.Height, info.Encoder, cfg.Kbps)

	s := &hostSession{conn: conn, src: src, cfg: cfg, logf: logf, control: control, clip: clip}
	s.cond = sync.NewCond(&s.mu)
	errs := make(chan error, 4)
	if clip != nil {
		go s.clipboard(ctx)
	}
	if cur, ok := src.(CursorSource); ok && cur.CursorUpdates() != nil {
		go s.cursor(ctx, cur.CursorUpdates())
	}
	if audio != nil {
		go s.audio(ctx, audio)
	}
	go func() { errs <- s.pump(ctx) }()
	go func() { errs <- s.send(ctx) }()
	go func() { errs <- s.receive(ctx) }()
	err = <-errs
	cancel()
	s.mu.Lock()
	s.closed = true
	s.cond.Broadcast()
	s.mu.Unlock()
	var bye *ByeError
	if errors.As(err, &bye) {
		return nil
	}
	return err
}

type hostSession struct {
	conn    *Conn
	src     Source
	cfg     Config
	logf    func(string, ...any)
	control bool
	clip    ClipboardSource

	mu          sync.Mutex
	cond        *sync.Cond
	queue       []Frame
	closed      bool
	awaitingKey bool
	paused      bool // the viewer is not in front: send nothing it would have to throw away
	congested   bool // set by the sender, consumed by rate control
	sentBytes   int64

	lastFeedback  Feedback
	lastFeedAt    time.Time
	lastDecrease  time.Time
	lastIncrease  time.Time
	stableSinceAt time.Time
}

// pump moves frames from the encoder into the bounded send queue. When the
// network falls behind, queued delta frames are stale: drop them all and
// resume at the next keyframe, so latency never accumulates.
func (s *hostSession) pump(ctx context.Context) error {
	frames := s.src.Frames()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-frames:
			if !ok {
				if err := s.src.Err(); err != nil {
					_ = s.conn.WriteJSON(MsgBye, Bye{Reason: err.Error()})
					return err
				}
				_ = s.conn.WriteJSON(MsgBye, Bye{Reason: "screen capture ended"})
				return errors.New("capture ended")
			}
			s.mu.Lock()
			switch {
			case s.paused:
				// Nobody is watching; the resume asks for a keyframe.
			case f.Key:
				s.queue = append(s.queue[:0], f)
				s.awaitingKey = false
			case s.awaitingKey:
				// Undecodable without the keyframe we asked for.
			case len(s.queue) >= maxQueue:
				s.queue = s.queue[:0]
				s.awaitingKey = true
				s.congested = true
				s.src.RequestKeyframe()
			default:
				s.queue = append(s.queue, f)
			}
			s.cond.Signal()
			s.mu.Unlock()
		}
	}
}

func (s *hostSession) send(ctx context.Context) error {
	for {
		s.mu.Lock()
		for len(s.queue) == 0 && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return ctx.Err()
		}
		f := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		if err := s.conn.Write(MsgVideo, EncodeVideo(f)); err != nil {
			return err
		}
		s.mu.Lock()
		s.sentBytes += int64(len(f.Data))
		s.mu.Unlock()
	}
}

func (s *hostSession) receive(ctx context.Context) error {
	for {
		kind, p, err := s.conn.Read()
		if err != nil {
			return err
		}
		switch kind {
		case MsgInput:
			if !s.control {
				continue // view-only: ignore input silently
			}
			e, err := DecodeInput(p)
			if err != nil {
				return err
			}
			if err := s.src.Inject(e); err != nil && !errors.Is(err, ErrInputUnsupported) {
				s.logf("remote desktop input: %v", err)
			}
		case MsgKeyframe:
			s.src.RequestKeyframe()
		case MsgPause:
			s.setPaused(len(p) == 1 && p[0] == 1)
		case MsgFeedback:
			var fb Feedback
			if json.Unmarshal(p, &fb) == nil && !s.isPaused() {
				s.adapt(fb, time.Now())
			}
		case MsgPing:
			if err := s.conn.Write(MsgPong, p); err != nil {
				return err
			}
		case MsgClip:
			if s.clip == nil || len(p) > MaxClipboard || !utf8.Valid(p) {
				continue
			}
			if err := s.clip.SetClipboard(string(p)); err != nil {
				s.logf("remote desktop clipboard: %v", err)
			}
		case MsgBye:
			var bye Bye
			_ = json.Unmarshal(p, &bye)
			return &ByeError{Reason: bye.Reason}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// setPaused stops or restarts the stream for a viewer that left or came back to the front. While
// paused the encoder runs at the lowest bitrate and its output is dropped; the resume restarts at
// a keyframe so the first picture is whole.
func (s *hostSession) setPaused(paused bool) {
	s.mu.Lock()
	if s.paused == paused {
		s.mu.Unlock()
		return
	}
	s.paused = paused
	s.queue = s.queue[:0]
	s.awaitingKey = !paused
	kbps := s.cfg.Kbps
	s.mu.Unlock()
	if paused {
		s.src.SetBitrate(minKbps)
		s.logf("remote desktop: viewer in the background, stream paused")
		return
	}
	s.src.SetBitrate(kbps)
	s.src.RequestKeyframe()
	s.lastFeedAt = time.Time{} // rate control starts over from the resumed stream
	s.logf("remote desktop: viewer in front, stream resumed")
}

func (s *hostSession) isPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

// cursor forwards pointer updates; they are small and never queued
// behind video for long, so the pointer stays responsive.
func (s *hostSession) cursor(ctx context.Context, updates <-chan Cursor) {
	for {
		select {
		case <-ctx.Done():
			return
		case c, ok := <-updates:
			if !ok {
				return
			}
			if s.isPaused() {
				continue
			}
			if err := s.conn.WriteJSON(MsgCursor, c); err != nil {
				return
			}
		}
	}
}

// audio forwards Opus packets as they come: they are small and late
// audio is worse than a short gap, so nothing is queued.
func (s *hostSession) audio(ctx context.Context, packets <-chan AudioPacket) {
	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-packets:
			if !ok {
				return
			}
			if s.isPaused() {
				continue
			}
			if err := s.conn.Write(MsgAudio, EncodeAudio(p)); err != nil {
				return
			}
		}
	}
}

// clipboard forwards host clipboard changes to the viewer.
func (s *hostSession) clipboard(ctx context.Context) {
	changes := s.clip.ClipboardChanges()
	for {
		select {
		case <-ctx.Done():
			return
		case text, ok := <-changes:
			if !ok {
				return
			}
			if len(text) > MaxClipboard || !utf8.Valid([]byte(text)) {
				continue
			}
			if err := s.conn.Write(MsgClip, []byte(text)); err != nil {
				return
			}
		}
	}
}

// adapt is additive-increase, multiplicative-decrease on the encoder target.
// Congestion is a dropped queue, a viewer that cannot keep up, or delivery
// well below what we sent.
func (s *hostSession) adapt(fb Feedback, now time.Time) {
	s.mu.Lock()
	congested := s.congested
	s.congested = false
	sent := s.sentBytes
	s.mu.Unlock()
	prev, prevAt := s.lastFeedback, s.lastFeedAt
	s.lastFeedback, s.lastFeedAt = fb, now
	if prevAt.IsZero() {
		s.stableSinceAt = now
		return
	}
	backlog := sent - fb.ReceivedBytes                // bytes in flight or buffered
	inflightLimit := int64(s.cfg.Kbps) * 1000 / 8 / 4 // a quarter second
	slow := fb.DecodeMs > 150 || fb.Dropped > prev.Dropped
	kbps := s.cfg.Kbps
	switch {
	case congested || slow || backlog > inflightLimit:
		if now.Sub(s.lastDecrease) >= time.Second {
			kbps = max(minKbps, kbps*7/10)
			s.lastDecrease = now
		}
		s.stableSinceAt = now
	case now.Sub(s.stableSinceAt) >= 2*time.Second && now.Sub(s.lastIncrease) >= 2*time.Second:
		kbps = min(s.cfg.MaxKbps, kbps*115/100+100)
		s.lastIncrease = now
	}
	if kbps != s.cfg.Kbps {
		s.cfg.Kbps = kbps
		s.src.SetBitrate(kbps)
	}
}

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
