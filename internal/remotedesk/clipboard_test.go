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
