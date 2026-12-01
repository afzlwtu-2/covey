//go:build linux && !android

package remotedesk

import (
	"os"
	"testing"
	"time"
)

// Moves the real pointer by 100 px and back through the uinput device and
// checks where the cursor plane lands. Needs root and a visible pointer:
// sudo DEVICEBRIDGE_TEST_UINPUT_LIVE=1 ./remotedesk.test -test.run UinputPointerLive
func TestUinputPointerLive(t *testing.T) {
	if os.Getenv("DEVICEBRIDGE_TEST_UINPUT_LIVE") != "1" {
		t.Skip("moves the real pointer; set DEVICEBRIDGE_TEST_UINPUT_LIVE=1 as root")
	}
	c, err := openKMSCard()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := c.scanout(0)
	if err != nil {
		t.Fatal(err)
	}
	u, err := newUinputInput()
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	time.Sleep(time.Second) // let the compositor add the device
	pos := func() (int64, int64) {
		cur, ok := c.cursor(s.CrtcID)
		if !ok {
			t.Fatal("no cursor plane is visible")
		}
		return int64(cur.X), int64(cur.Y)
	}
	x0, y0 := pos()
	norm := func(px int64, size uint32) uint16 {
		return uint16(max(0, min(65535, px*65535/int64(size-1))))
	}
	// Plane position is pointer minus hotspot; move relative to it.
	to := func(x, y int64) (int64, int64) {
		if err := u.Inject(Event{Kind: InPointerMove, X: norm(x, s.Width), Y: norm(y, s.Height)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		return pos()
	}
	// First absolute event: learn the hotspot offset at the current spot.
	ax, ay := to(x0+20, y0+20)
	hx, hy := x0+20-ax, y0+20-ay
	bx, by := to(x0+120, y0+20)
	_, _ = to(x0+hx, y0+hy) // back where it was
	t.Logf("screen %dx%d start plane (%d,%d) hotspot (%d,%d) after +100px x: plane (%d,%d)", s.Width, s.Height, x0, y0, hx, hy, bx, by)
	if d := bx - ax; d < 97 || d > 103 || by != ay {
		t.Fatalf("pointer moved by (%d,%d), want (100,0)", bx-ax, by-ay)
	}
}
