//go:build linux && !android

package remotedesk

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// uinput virtual devices for the root capture helper: an absolute pointer
// (like a VM tablet, so clicks land exactly where the viewer points) and a
// keyboard. They work under any compositor, the lock screen included, and
// are removed when the session ends.

const (
	evSyn = 0x00
	evKey = 0x01
	evRel = 0x02
	evAbs = 0x03

	relHWheel      = 0x06
	relWheel       = 0x08
	relWheelHiRes  = 0x0b
	relHWheelHiRes = 0x0c
	absX           = 0x00
	absY           = 0x01
	btnLeft        = 0x110
	btnExtra       = 0x114
	uinputMaxName  = 80
)

func uinputIOW(nr, size uintptr) uintptr { return (1 << 30) | (size << 16) | ('U' << 8) | nr }
func uinputIO(nr uintptr) uintptr        { return ('U' << 8) | nr }

type uinputSetup struct {
	Bustype, Vendor, Product, Version uint16
	Name                              [uinputMaxName]byte
	FFEffectsMax                      uint32
}

type uinputAbsSetup struct {
	Code                                    uint16
	_                                       uint16
	Value, Min, Max, Fuzz, Flat, Resolution int32
}

var (
	uiDevCreate  = uinputIO(1)
	uiDevDestroy = uinputIO(2)
	uiDevSetup   = uinputIOW(3, unsafe.Sizeof(uinputSetup{}))
	uiAbsSetup   = uinputIOW(4, unsafe.Sizeof(uinputAbsSetup{}))
	uiSetEvBit   = uinputIOW(100, 4)
	uiSetKeyBit  = uinputIOW(101, 4)
	uiSetRelBit  = uinputIOW(102, 4)
	uiSetAbsBit  = uinputIOW(103, 4)
)

type uinputDevice struct{ fd int }

func uinputIoctl(fd int, req, arg uintptr) error {
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, arg); e != 0 {
		return e
	}
	return nil
}

func newUinput(name string, product uint16, setup func(fd int) error) (*uinputDevice, error) {
	fd, err := unix.Open("/dev/uinput", unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/uinput: %w", err)
	}
	if err := setup(fd); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	s := uinputSetup{Bustype: 0x06 /* BUS_VIRTUAL */, Vendor: 0x1d6b, Product: product, Version: 1}
	copy(s.Name[:uinputMaxName-1], name)
	if err := uinputIoctl(fd, uiDevSetup, uintptr(unsafe.Pointer(&s))); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("uinput setup: %w", err)
	}
	if err := uinputIoctl(fd, uiDevCreate, 0); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("uinput create: %w", err)
	}
	return &uinputDevice{fd: fd}, nil
}

func setBits(fd int, req uintptr, codes ...int) error {
	for _, c := range codes {
		if err := uinputIoctl(fd, req, uintptr(c)); err != nil {
			return err
		}
	}
	return nil
}

func (d *uinputDevice) emit(events ...[3]int32) error {
	buf := make([]byte, 0, 24*(len(events)+1))
	put := func(typ, code uint16, value int32) {
		var e [24]byte // struct input_event on 64-bit: timeval, type, code, value
		binary.LittleEndian.PutUint16(e[16:], typ)
		binary.LittleEndian.PutUint16(e[18:], code)
		binary.LittleEndian.PutUint32(e[20:], uint32(value))
		buf = append(buf, e[:]...)
	}
	for _, e := range events {
		put(uint16(e[0]), uint16(e[1]), e[2])
	}
	put(evSyn, 0, 0)
	_, err := unix.Write(d.fd, buf)
	return err
}

func (d *uinputDevice) Close() {
	_ = uinputIoctl(d.fd, uiDevDestroy, 0)
	_ = unix.Close(d.fd)
}

// uinputInput turns db-rd/1 events into uinput events.
type uinputInput struct {
	pointer, keyboard *uinputDevice
	touchID           int // pointer id that acts as the left button, -1 if none
}

func newUinputInput() (*uinputInput, error) {
	pointer, err := newUinput("DeviceBridge remote pointer", 0xdb01, func(fd int) error {
		if err := setBits(fd, uiSetEvBit, evKey, evRel, evAbs); err != nil {
			return err
		}
		for c := btnLeft; c <= btnExtra; c++ {
			if err := setBits(fd, uiSetKeyBit, c); err != nil {
				return err
			}
		}
		if err := setBits(fd, uiSetRelBit, relWheel, relHWheel, relWheelHiRes, relHWheelHiRes); err != nil {
			return err
		}
		for _, code := range []uint16{absX, absY} {
			if err := setBits(fd, uiSetAbsBit, int(code)); err != nil {
				return err
			}
			a := uinputAbsSetup{Code: code, Max: 65535}
			if err := uinputIoctl(fd, uiAbsSetup, uintptr(unsafe.Pointer(&a))); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	keyboard, err := newUinput("DeviceBridge remote keyboard", 0xdb02, func(fd int) error {
		if err := setBits(fd, uiSetEvBit, evKey); err != nil {
			return err
		}
		for c := 1; c < 248; c++ {
			if err := setBits(fd, uiSetKeyBit, c); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		pointer.Close()
		return nil, err
	}
	return &uinputInput{pointer: pointer, keyboard: keyboard, touchID: -1}, nil
}

func (u *uinputInput) Close() {
	u.pointer.Close()
	u.keyboard.Close()
}

func (u *uinputInput) move(x, y uint16) [][3]int32 {
	return [][3]int32{{evAbs, absX, int32(x)}, {evAbs, absY, int32(y)}}
}

func (u *uinputInput) Inject(e Event) error {
	switch e.Kind {
	case InPointerMove:
		return u.pointer.emit(u.move(e.X, e.Y)...)
	case InPointerButton:
		code, ok := evdevButtons[e.Button]
		if !ok {
			return ErrInputUnsupported
		}
		return u.pointer.emit(append(u.move(e.X, e.Y), [3]int32{evKey, code, int32(b2u(e.Down))})...)
	case InWheel:
		var ev [][3]int32
		// Viewers send 1/120 detents with "up" positive; evdev wheel is
		// the same convention.
		if e.DY != 0 {
			ev = append(ev, [3]int32{evRel, relWheelHiRes, int32(e.DY)})
			if e.DY%120 == 0 {
				ev = append(ev, [3]int32{evRel, relWheel, int32(e.DY / 120)})
			}
		}
		if e.DX != 0 {
			ev = append(ev, [3]int32{evRel, relHWheelHiRes, int32(e.DX)})
			if e.DX%120 == 0 {
				ev = append(ev, [3]int32{evRel, relHWheel, int32(e.DX / 120)})
			}
		}
		if len(ev) == 0 {
			return nil
		}
		return u.pointer.emit(ev...)
	case InKey:
		if e.Code == 0 || e.Code >= 248 {
			return ErrInputUnsupported
		}
		return u.keyboard.emit([3]int32{evKey, int32(e.Code), int32(b2u(e.Down))})
	case InText:
		for _, r := range e.Text {
			code, shift, ok := asciiKey(r)
			if !ok {
				continue
			}
			var ev [][3]int32
			if shift {
				ev = append(ev, [3]int32{evKey, keyLeftShift, 1})
			}
			ev = append(ev, [3]int32{evKey, code, 1})
			if err := u.keyboard.emit(ev...); err != nil {
				return err
			}
			ev = [][3]int32{{evKey, code, 0}}
			if shift {
				ev = append(ev, [3]int32{evKey, keyLeftShift, 0})
			}
			if err := u.keyboard.emit(ev...); err != nil {
				return err
			}
		}
		return nil
	case InTouch:
		// A desktop has no touchscreen: the first finger drives the
		// pointer with the left button held.
		switch {
		case e.Action == TouchDown && u.touchID < 0:
			u.touchID = int(e.ID)
			return u.pointer.emit(append(u.move(e.X, e.Y), [3]int32{evKey, btnLeft, 1})...)
		case int(e.ID) != u.touchID:
			return nil
		case e.Action == TouchMove:
			return u.pointer.emit(u.move(e.X, e.Y)...)
		default:
			u.touchID = -1
			return u.pointer.emit(append(u.move(e.X, e.Y), [3]int32{evKey, btnLeft, 0})...)
		}
	}
	return ErrInputUnsupported
}

// UinputSelfTest creates the remote input devices, checks the kernel lists
// them and writes an event that has no visible effect (a zero wheel step).
func UinputSelfTest() error {
	u, err := newUinputInput()
	if err != nil {
		return err
	}
	defer u.Close()
	time.Sleep(200 * time.Millisecond)
	list, err := os.ReadFile("/proc/bus/input/devices")
	if err != nil {
		return err
	}
	for _, name := range []string{"DeviceBridge remote pointer", "DeviceBridge remote keyboard"} {
		if !strings.Contains(string(list), name) {
			return fmt.Errorf("%s was not registered", name)
		}
	}
	return u.pointer.emit([3]int32{evRel, relWheelHiRes, 0})
}
