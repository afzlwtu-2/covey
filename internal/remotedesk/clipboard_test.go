package remotedesk

import (
	"context"
	"net"
	"sync"
	"testing"
)

type clipFake struct {
	*fakeSource
	changes chan string
	mu      sync.Mutex
	set     []string
}

func (c *clipFake) ClipboardChanges() <-chan string { return c.changes }
func (c *clipFake) SetClipboard(t string) error {
	c.mu.Lock()
	c.set = append(c.set, t)
	c.mu.Unlock()
	return nil
}

type clipBackend struct{ src *clipFake }

func (b clipBackend) ID() string                                   { return "clip-v1" }
func (b clipBackend) Open(context.Context, Config) (Source, error) { return b.src, nil }

func startClipSession(t *testing.T, control bool) (*Conn, *clipFake, Hello) {
	t.Helper()
	hostSide, viewSide := net.Pipe()
	src := &clipFake{fakeSource: &fakeSource{frames: make(chan Frame, 4)}, changes: make(chan string, 4)}
	go func() {
		_ = Serve(context.Background(), NewConn(hostSide), HostOptions{Backend: clipBackend{src}, Control: control})
		hostSide.Close()
	}()
	t.Cleanup(func() { viewSide.Close() })
	v := NewConn(viewSide)
	_ = v.WriteJSON(MsgHello, Hello{Version: Version, Role: "viewer", Codecs: []string{"h264"}})
	_ = v.WriteJSON(MsgConfig, Config{InputMode: "mouse"})
	var hello Hello
	var cfg Config
	if err := v.ReadJSON(MsgHello, &hello); err != nil {
		t.Fatal(err)
	}
	if err := v.ReadJSON(MsgConfig, &cfg); err != nil {
		t.Fatal(err)
	}
	return v, src, hello
}

func TestClipboardSyncNeedsControl(t *testing.T) {
	v, src, hello := startClipSession(t, true)
	if !hello.Clipboard {
		t.Fatal("control session did not offer the clipboard")
	}
	src.changes <- "from host ✓"
	if kind, p, err := v.Read(); err != nil || kind != MsgClip || string(p) != "from host ✓" {
		t.Fatalf("host clipboard: %d %q %v", kind, p, err)
	}
	_ = v.Write(MsgClip, []byte("from viewer"))
	_ = v.Write(MsgClip, []byte{0xff, 0xfe}) // not UTF-8: ignored
	waitFor(t, func() bool { src.mu.Lock(); defer src.mu.Unlock(); return len(src.set) == 1 })
	if src.set[0] != "from viewer" {
		t.Fatalf("set %q", src.set)
	}

	// View-only viewers neither see nor change the clipboard.
	v2, src2, hello2 := startClipSession(t, false)
	if hello2.Clipboard {
		t.Fatal("view-only session offered the clipboard")
	}
	src2.changes <- "secret"
	_ = v2.Write(MsgClip, []byte("overwrite"))
	_ = v2.Write(MsgPing, []byte("12345678"))
	if kind, _, _ := v2.Read(); kind != MsgPong {
		t.Fatalf("view-only got message %d before pong", kind)
	}
	src2.mu.Lock()
	defer src2.mu.Unlock()
	if len(src2.set) != 0 {
		t.Fatal("view-only viewer changed the clipboard")
	}
}

type cursorFake struct {
	*fakeSource
	updates chan Cursor
}

func (c *cursorFake) CursorUpdates() <-chan Cursor { return c.updates }

type cursorBackend struct{ src *cursorFake }

func (b cursorBackend) ID() string                                   { return "cursor-v1" }
func (b cursorBackend) Open(context.Context, Config) (Source, error) { return b.src, nil }

// Cursor updates reach every viewer, view-only included: the pointer is
// part of the picture.
func TestCursorUpdatesForwarded(t *testing.T) {
	hostSide, viewSide := net.Pipe()
	src := &cursorFake{fakeSource: &fakeSource{frames: make(chan Frame, 4)}, updates: make(chan Cursor, 4)}
	go func() {
		_ = Serve(context.Background(), NewConn(hostSide), HostOptions{Backend: cursorBackend{src}, Control: false})
		hostSide.Close()
	}()
	defer viewSide.Close()
	v := NewConn(viewSide)
	_ = v.WriteJSON(MsgHello, Hello{Version: Version, Role: "viewer", Codecs: []string{"h264"}})
	_ = v.WriteJSON(MsgConfig, Config{InputMode: "view"})
	var hello Hello
	var cfg Config
	if err := v.ReadJSON(MsgHello, &hello); err != nil {
		t.Fatal(err)
	}
	if err := v.ReadJSON(MsgConfig, &cfg); err != nil {
		t.Fatal(err)
	}
	src.updates <- Cursor{Visible: true, X: 116, Y: 18, ScreenW: 1920, ScreenH: 1080, Serial: 1, PNG: []byte{0x89, 'P', 'N', 'G'}}
	var got Cursor
	if err := v.ReadJSON(MsgCursor, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Visible || got.X != 116 || got.ScreenW != 1920 || got.Serial != 1 || string(got.PNG[1:]) != "PNG" {
		t.Fatalf("cursor %+v", got)
	}
}
