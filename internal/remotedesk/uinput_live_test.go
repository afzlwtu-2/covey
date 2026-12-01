//go:build linux && !android

package remotedesk

import (
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"
)

type drmObjGetProperties struct {
	PropsPtr, ValuesPtr      uint64
	CountProps, ObjID, ObjTy uint32
	_                        uint32
}

type drmGetProperty struct {
	ValuesPtr, EnumBlobPtr uint64
	PropID, Flags          uint32
	Name                   [32]byte
	CountValues, CountEnum uint32
}

// cursorPos reads CRTC_X/CRTC_Y of the small (cursor) plane on crtc.
func (c *kmsCard) cursorPos(t *testing.T, crtc uint32) (int64, int64) {
	t.Helper()
	ps, err := c.planes()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.CrtcID != crtc || p.Width > 512 {
			continue
		}
		q := drmObjGetProperties{ObjID: p.PlaneID, ObjTy: 0xeeeeeeee}
		if err := drmIoctl(c.fd, drmIOWR(0xB9, unsafe.Sizeof(q)), unsafe.Pointer(&q)); err != nil {
			t.Fatal(err)
		}
		ids := make([]uint32, q.CountProps)
		vals := make([]uint64, q.CountProps)
		q.PropsPtr = uint64(uintptr(unsafe.Pointer(&ids[0])))
		q.ValuesPtr = uint64(uintptr(unsafe.Pointer(&vals[0])))
		if err := drmIoctl(c.fd, drmIOWR(0xB9, unsafe.Sizeof(q)), unsafe.Pointer(&q)); err != nil {
			t.Fatal(err)
		}
		x, y := int64(-1), int64(-1)
		for i, id := range ids {
			gp := drmGetProperty{PropID: id}
			if err := drmIoctl(c.fd, drmIOWR(0xAA, unsafe.Sizeof(gp)), unsafe.Pointer(&gp)); err != nil {
				continue
			}
			switch strings.TrimRight(string(gp.Name[:]), "\x00") {
			case "CRTC_X":
				x = int64(int32(vals[i]))
			case "CRTC_Y":
				y = int64(int32(vals[i]))
			}
		}
		return x, y
	}
	t.Fatal("no cursor plane is visible")
	return 0, 0
}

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
	// Plane CRTC_X/CRTC_Y are atomic properties.
	atomic := drmSetClientCap{Capability: 3, Value: 1}
	if err := drmIoctl(c.fd, ioctlSetClientCap, unsafe.Pointer(&atomic)); err != nil {
		t.Fatal("atomic cap:", err)
	}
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
	x0, y0 := c.cursorPos(t, s.CrtcID)
	norm := func(px int64, size uint32) uint16 {
		return uint16(max(0, min(65535, px*65535/int64(size-1))))
	}
	// Plane position is pointer minus hotspot; move relative to it.
	to := func(x, y int64) (int64, int64) {
		if err := u.Inject(Event{Kind: InPointerMove, X: norm(x, s.Width), Y: norm(y, s.Height)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		return c.cursorPos(t, s.CrtcID)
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
