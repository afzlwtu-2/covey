package remotedesk

import (
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

// Input kinds. Positions are normalized to 0..65535 across the shared
// screen, so they are independent of the encoded resolution.
const (
	InPointerMove   byte = 1 // x, y
	InPointerButton byte = 2 // button, down, x, y
	InWheel         byte = 3 // dx, dy in 1/120 detents; positive dy scrolls up, positive dx right (evdev)
	InKey           byte = 4 // Linux evdev key code, down
	InText          byte = 5 // UTF-8 text to type
	InTouch         byte = 6 // id, action, x, y
	InAction        byte = 7 // global action code
	InPointerRel    byte = 8 // dx, dy in host pixels (relative mouse mode)
)

// Pointer buttons (Linux BTN_* order).
const (
	ButtonLeft    = 1
	ButtonMiddle  = 2
	ButtonRight   = 3
	ButtonBack    = 4
	ButtonForward = 5
)

// Touch actions.
const (
	TouchDown   = 0
	TouchMove   = 1
	TouchUp     = 2
	TouchCancel = 3
)

// Global actions, mainly for Android hosts.
const (
	ActionBack          = 1
	ActionHome          = 2
	ActionRecents       = 3
	ActionPower         = 4
	ActionVolumeUp      = 5
	ActionVolumeDown    = 6
	ActionNotifications = 7
)

// Event is one decoded input event.
type Event struct {
	Kind   byte
	X, Y   uint16 // normalized position
	DX, DY int16
	Button byte
	Down   bool
	Code   uint16 // evdev key code or action code
	ID     byte   // touch pointer id
	Action byte   // touch action
	Text   string
}

const maxTextInput = 4096

func EncodeInput(e Event) []byte {
	switch e.Kind {
	case InPointerMove:
		p := []byte{e.Kind, 0, 0, 0, 0}
		binary.BigEndian.PutUint16(p[1:], e.X)
		binary.BigEndian.PutUint16(p[3:], e.Y)
		return p
	case InPointerButton:
		p := []byte{e.Kind, e.Button, b2u(e.Down), 0, 0, 0, 0}
		binary.BigEndian.PutUint16(p[3:], e.X)
		binary.BigEndian.PutUint16(p[5:], e.Y)
		return p
	case InWheel, InPointerRel:
		p := []byte{e.Kind, 0, 0, 0, 0}
		binary.BigEndian.PutUint16(p[1:], uint16(e.DX))
		binary.BigEndian.PutUint16(p[3:], uint16(e.DY))
		return p
	case InKey:
		p := []byte{e.Kind, 0, 0, b2u(e.Down)}
		binary.BigEndian.PutUint16(p[1:], e.Code)
		return p
	case InText:
		return append([]byte{e.Kind}, e.Text...)
	case InTouch:
		p := []byte{e.Kind, e.ID, e.Action, 0, 0, 0, 0}
		binary.BigEndian.PutUint16(p[3:], e.X)
		binary.BigEndian.PutUint16(p[5:], e.Y)
		return p
	case InAction:
		return []byte{e.Kind, byte(e.Code)}
	}
	return nil
}

var errBadInput = errors.New("malformed remote desktop input")

func DecodeInput(p []byte) (Event, error) {
	if len(p) == 0 {
		return Event{}, errBadInput
	}
	e := Event{Kind: p[0]}
	need := map[byte]int{InPointerMove: 5, InPointerButton: 7, InWheel: 5, InPointerRel: 5, InKey: 4, InTouch: 7, InAction: 2}
	if n, ok := need[e.Kind]; ok && len(p) != n {
		return Event{}, errBadInput
	}
	switch e.Kind {
	case InPointerMove:
		e.X, e.Y = binary.BigEndian.Uint16(p[1:]), binary.BigEndian.Uint16(p[3:])
	case InPointerButton:
		e.Button, e.Down = p[1], p[2] != 0
		e.X, e.Y = binary.BigEndian.Uint16(p[3:]), binary.BigEndian.Uint16(p[5:])
		if e.Button < ButtonLeft || e.Button > ButtonForward {
			return Event{}, errBadInput
		}
	case InWheel, InPointerRel:
		e.DX, e.DY = int16(binary.BigEndian.Uint16(p[1:])), int16(binary.BigEndian.Uint16(p[3:]))
	case InKey:
		e.Code, e.Down = binary.BigEndian.Uint16(p[1:]), p[3] != 0
		if e.Code == 0 || e.Code > 0x2ff {
			return Event{}, errBadInput
		}
	case InText:
		if len(p)-1 > maxTextInput || !utf8.Valid(p[1:]) {
			return Event{}, errBadInput
		}
		e.Text = string(p[1:])
	case InTouch:
		e.ID, e.Action = p[1], p[2]
		e.X, e.Y = binary.BigEndian.Uint16(p[3:]), binary.BigEndian.Uint16(p[5:])
		if e.ID > 9 || e.Action > TouchCancel {
			return Event{}, errBadInput
		}
	case InAction:
		e.Code = uint16(p[1])
		if e.Code < ActionBack || e.Code > ActionNotifications {
			return Event{}, errBadInput
		}
	default:
		return Event{}, errBadInput
	}
	return e, nil
}

func b2u(b bool) byte {
	if b {
		return 1
	}
	return 0
}
