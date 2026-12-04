package remotedesk

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeSource struct {
	frames   chan Frame
	mu       sync.Mutex
	events   []Event
	keyReqs  int
	bitrates []int
}

func (f *fakeSource) Info() SourceInfo {
	return SourceInfo{Width: 1920, Height: 1080, Encoder: "fake", Inputs: []string{"pointer", "keyboard"}}
}
func (f *fakeSource) Frames() <-chan Frame { return f.frames }
func (f *fakeSource) Err() error           { return nil }
func (f *fakeSource) SetBitrate(k int) {
	f.mu.Lock()
	f.bitrates = append(f.bitrates, k)
	f.mu.Unlock()
}
func (f *fakeSource) RequestKeyframe() { f.mu.Lock(); f.keyReqs++; f.mu.Unlock() }
func (f *fakeSource) Inject(e Event) error {
	f.mu.Lock()
	f.events = append(f.events, e)
	f.mu.Unlock()
	return nil
}
func (f *fakeSource) Close() error { return nil }

type fakeBackend struct{ src *fakeSource }

func (b fakeBackend) ID() string                                   { return "fake-v1" }
func (b fakeBackend) Open(context.Context, Config) (Source, error) { return b.src, nil }

func startSession(t *testing.T, control bool, cfg Config) (*Conn, *fakeSource, Hello, Config, chan error) {
	t.Helper()
	hostSide, viewSide := net.Pipe()
	src := &fakeSource{frames: make(chan Frame, 16)}
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), NewConn(hostSide), HostOptions{Backend: fakeBackend{src}, Control: control})
		hostSide.Close()
	}()
	v := NewConn(viewSide)
	if err := v.WriteJSON(MsgHello, Hello{Version: Version, Role: "viewer", Codecs: []string{"h264"}}); err != nil {
		t.Fatal(err)
	}
	if err := v.WriteJSON(MsgConfig, cfg); err != nil {
		t.Fatal(err)
	}
	var hh Hello
	var eff Config
	if err := v.ReadJSON(MsgHello, &hh); err != nil {
		t.Fatal(err)
	}
	if err := v.ReadJSON(MsgConfig, &eff); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { viewSide.Close() })
	return v, src, hh, eff, done
}

func TestSessionVideoInputAndViewOnly(t *testing.T) {
	v, src, hello, eff, _ := startSession(t, true, Config{FPS: 500, MaxKbps: 1, Width: 1281, InputMode: "mouse"})
	if !hello.Control || hello.ScreenWidth != 1920 || eff.FPS != 120 || eff.MaxKbps != minKbps || eff.Width != 1280 {
		t.Fatalf("hello=%+v config=%+v", hello, eff)
	}
	src.frames <- Frame{Key: true, PTS: 7, Data: []byte{0, 0, 1, 0x65, 1}}
	kind, p, err := v.Read()
	if err != nil || kind != MsgVideo {
		t.Fatalf("kind=%d err=%v", kind, err)
	}
	if f, _ := DecodeVideo(p); !f.Key || f.PTS != 7 || len(f.Data) != 5 {
		t.Fatalf("frame %+v", f)
	}
	for _, e := range []Event{
		{Kind: InPointerButton, Button: ButtonLeft, Down: true, X: 100, Y: 200},
		{Kind: InKey, Code: 30, Down: true},
		{Kind: InText, Text: "aap kaise hain"},
		{Kind: InTouch, ID: 1, Action: TouchMove, X: 65535, Y: 1},
	} {
		if err := v.Write(MsgInput, EncodeInput(e)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { src.mu.Lock(); defer src.mu.Unlock(); return len(src.events) == 4 })
	if src.events[2].Text != "aap kaise hain" || src.events[3].X != 65535 {
		t.Fatalf("events %+v", src.events)
	}

	// A view-only session ignores input.
	v2, src2, hello2, eff2, _ := startSession(t, false, Config{InputMode: "mouse"})
	if hello2.Control || eff2.InputMode != "view" {
		t.Fatalf("view-only hello=%+v config=%+v", hello2, eff2)
	}
	_ = v2.Write(MsgInput, EncodeInput(Event{Kind: InKey, Code: 30, Down: true}))
	_ = v2.Write(MsgPing, []byte("12345678"))
	if kind, p, _ := v2.Read(); kind != MsgPong || string(p) != "12345678" {
		t.Fatalf("pong %d %q", kind, p)
	}
	src2.mu.Lock()
	defer src2.mu.Unlock()
	if len(src2.events) != 0 {
		t.Fatal("view-only session injected input")
	}
}

func TestStaleFramesDropUntilKeyframe(t *testing.T) {
	src := &fakeSource{frames: make(chan Frame, 64)}
	s := &hostSession{src: src, cfg: Config{Kbps: 8000, MaxKbps: 20000}}
	s.cond = sync.NewCond(&s.mu)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = s.pump(ctx) }()
	defer cancel()
	// Nobody sends: the queue fills, then everything is dropped.
	for i := range maxQueue + 2 {
		src.frames <- Frame{PTS: int64(i), Data: []byte{1}}
	}
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.awaitingKey })
	src.frames <- Frame{PTS: 100, Data: []byte{2}} // delta frame: discarded
	src.frames <- Frame{Key: true, PTS: 101, Data: []byte{3}}
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return !s.awaitingKey })
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) != 1 || s.queue[0].PTS != 101 || src.keyReqs != 1 || !s.congested {
		t.Fatalf("queue=%+v keyReqs=%d congested=%v", s.queue, src.keyReqs, s.congested)
	}
}

func TestBitrateAdaptation(t *testing.T) {
	src := &fakeSource{}
	s := &hostSession{src: src, cfg: Config{Kbps: 8000, MaxKbps: 20000}}
	s.cond = sync.NewCond(&s.mu)
	t0 := time.Unix(1000, 0)
	s.adapt(Feedback{}, t0)
	s.congested = true
	s.adapt(Feedback{}, t0.Add(1500*time.Millisecond))
	if s.cfg.Kbps != 5600 {
		t.Fatalf("after congestion kbps=%d", s.cfg.Kbps)
	}
	// Stable for over two seconds: grow.
	s.adapt(Feedback{}, t0.Add(4*time.Second))
	if s.cfg.Kbps <= 5600 {
		t.Fatalf("no increase: %d", s.cfg.Kbps)
	}
	// A viewer that cannot keep up is congestion too.
	before := s.cfg.Kbps
	s.adapt(Feedback{DecodeMs: 400}, t0.Add(6*time.Second))
	if s.cfg.Kbps >= before {
		t.Fatalf("slow decoder did not reduce: %d", s.cfg.Kbps)
	}
}

func TestInputRejectsMalformed(t *testing.T) {
	for _, p := range [][]byte{nil, {99}, {InPointerMove, 1}, {InKey, 0, 0, 1}, {InTouch, 12, 0, 0, 0, 0, 0}, {InAction, 42}, {InText, 0xff}} {
		if _, err := DecodeInput(p); err == nil {
			t.Fatalf("accepted %v", p)
		}
	}
	e := Event{Kind: InWheel, DX: -120, DY: 240}
	if got, err := DecodeInput(EncodeInput(e)); err != nil || got != e {
		t.Fatalf("wheel round trip %+v %v", got, err)
	}
}

func TestHostRejectsUnknownVersion(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), NewConn(a), HostOptions{Backend: fakeBackend{&fakeSource{}}})
	}()
	v := NewConn(b)
	_ = v.WriteJSON(MsgHello, Hello{Version: "covey-rd/9", Codecs: []string{"h264"}})
	var h Hello
	var bye *ByeError
	if err := v.ReadJSON(MsgHello, &h); !errors.As(err, &bye) {
		t.Fatalf("expected bye, got %v", err)
	}
	if err := <-done; err == nil {
		t.Fatal("host accepted an unknown version")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A viewer that leaves the front pauses the stream: no video, sound or pointer
// updates reach it, and the resume starts at a keyframe at the old bitrate.
func TestPausedViewerGetsNoStream(t *testing.T) {
	src := &fakeSource{frames: make(chan Frame, 64)}
	s := &hostSession{src: src, cfg: Config{Kbps: 8000, MaxKbps: 20000}, logf: func(string, ...any) {}}
	s.cond = sync.NewCond(&s.mu)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = s.pump(ctx) }()
	defer cancel()
	src.frames <- Frame{Key: true, PTS: 1, Data: []byte{1}}
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.queue) == 1 })

	s.setPaused(true)
	for i := range 5 {
		src.frames <- Frame{Key: i == 2, PTS: int64(10 + i), Data: []byte{2}}
	}
	waitFor(t, func() bool { return len(src.frames) == 0 })
	time.Sleep(20 * time.Millisecond) // let the pump take the last frame
	s.mu.Lock()
	if len(s.queue) != 0 {
		t.Fatalf("paused host queued %+v", s.queue)
	}
	s.mu.Unlock()

	s.setPaused(false)
	src.frames <- Frame{PTS: 20, Data: []byte{3}} // delta frame before the keyframe: dropped
	src.frames <- Frame{Key: true, PTS: 21, Data: []byte{4}}
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.queue) == 1 })
	s.mu.Lock()
	defer s.mu.Unlock()
	src.mu.Lock()
	defer src.mu.Unlock()
	if s.queue[0].PTS != 21 || src.keyReqs != 1 || len(src.bitrates) != 2 || src.bitrates[0] != minKbps || src.bitrates[1] != 8000 {
		t.Fatalf("queue=%+v keyReqs=%d bitrates=%v", s.queue, src.keyReqs, src.bitrates)
	}
}

// Over the wire: a paused session answers pings but sends no video until resumed.
func TestPauseMessageOverTheWire(t *testing.T) {
	v, src, _, _, _ := startSession(t, true, Config{InputMode: "mouse"})
	if err := v.Write(MsgPause, []byte{1}); err != nil {
		t.Fatal(err)
	}
	// The ping is read after the pause, so the host is paused when the pong arrives.
	_ = v.Write(MsgPing, []byte("12345678"))
	if kind, _, _ := v.Read(); kind != MsgPong {
		t.Fatalf("got %d, want pong", kind)
	}
	// A delta frame is dropped whether it lands before or after the resume.
	src.frames <- Frame{PTS: 1, Data: []byte{1}}
	_ = v.Write(MsgPause, []byte{0})
	_ = v.Write(MsgPing, []byte("abcdefgh"))
	if kind, p, _ := v.Read(); kind != MsgPong || string(p) != "abcdefgh" {
		t.Fatalf("got %d %q while paused, want pong", kind, p)
	}
	src.frames <- Frame{Key: true, PTS: 2, Data: []byte{2}}
	kind, p, err := v.Read()
	if err != nil || kind != MsgVideo {
		t.Fatalf("kind=%d err=%v", kind, err)
	}
	if f, _ := DecodeVideo(p); f.PTS != 2 {
		t.Fatalf("resumed with frame %+v", f)
	}
}
