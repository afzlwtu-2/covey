//go:build linux && !android

package remotedesk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// The Wayland backend uses the xdg-desktop-portal RemoteDesktop session
// with an attached ScreenCast: the compositor streams the monitor through
// PipeWire (frames only when the screen changes) and injects input through
// the portal. The first session shows the desktop's approval dialog on this
// computer; the returned restore token is kept so later sessions start
// without asking again until the user revokes it.

const (
	portalDest   = "org.freedesktop.portal.Desktop"
	portalPath   = "/org/freedesktop/portal/desktop"
	ifaceRD      = "org.freedesktop.portal.RemoteDesktop"
	ifaceSC      = "org.freedesktop.portal.ScreenCast"
	ifaceRequest = "org.freedesktop.portal.Request"
	ifaceSession = "org.freedesktop.portal.Session"

	deviceKeyboard      = 1
	devicePointer       = 2
	deviceTouch         = 4
	sourceMonitor       = 1
	cursorEmbedded      = 2
	persistUntilRevoked = 2
)

func init() {
	Register(BackendSpec{
		ID:        "wayland-portal-v1",
		Priority:  100,
		Available: waylandAvailable,
		New:       func() Backend { return &waylandBackend{} },
	})
}

func waylandAvailable() error {
	if os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("XDG_SESSION_TYPE") != "wayland" {
		// The agent's systemd user environment may lack WAYLAND_DISPLAY; the
		// portal still works if a Wayland session runs for this user.
		if _, err := os.Stat(filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "wayland-0")); err != nil {
			return errors.New("no Wayland session is running for this user")
		}
	}
	a, err := loadGst()
	if err != nil {
		return err
	}
	if !a.has("pipewiresrc") {
		return errors.New("GStreamer PipeWire source is missing (gst-plugin-pipewire)")
	}
	if _, err := pickEncoder(a); err != nil {
		return err
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return errors.New("the desktop session bus is unavailable")
	}
	defer conn.Close()
	obj := conn.Object(portalDest, portalPath)
	for _, iface := range []string{ifaceRD, ifaceSC} {
		if _, err := obj.GetProperty(iface + ".version"); err != nil {
			return fmt.Errorf("the desktop portal does not offer %s", iface[strings.LastIndex(iface, ".")+1:])
		}
	}
	return nil
}

type waylandBackend struct{}

func (*waylandBackend) ID() string { return "wayland-portal-v1" }

func tokenPath() string {
	if StateDir == "" {
		return ""
	}
	return filepath.Join(StateDir, "remote-desktop", "portal-restore-token")
}

func (b *waylandBackend) Open(ctx context.Context, cfg Config) (Source, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	p := &portalSession{conn: conn, obj: conn.Object(portalDest, portalPath)}
	src, err := p.open(ctx, cfg)
	if err != nil {
		p.close()
		return nil, err
	}
	return withDesktopExtras(src, cfg), nil
}

type portalSession struct {
	conn    *dbus.Conn
	obj     dbus.BusObject
	session dbus.ObjectPath
	stream  uint32
	width   int
	height  int
	devices uint32
	once    sync.Once
}

func randToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "db" + hex.EncodeToString(b)
}

// request calls a portal method that answers through a Request object and
// waits for its Response signal.
func (p *portalSession) request(ctx context.Context, method string, args ...any) (map[string]dbus.Variant, error) {
	token := randToken()
	sender := strings.ReplaceAll(strings.TrimPrefix(p.conn.Names()[0], ":"), ".", "_")
	path := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/portal/desktop/request/%s/%s", sender, token))
	if err := p.conn.AddMatchSignal(dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(ifaceRequest), dbus.WithMatchMember("Response")); err != nil {
		return nil, err
	}
	defer p.conn.RemoveMatchSignal(dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(ifaceRequest), dbus.WithMatchMember("Response"))
	signals := make(chan *dbus.Signal, 4)
	p.conn.Signal(signals)
	defer p.conn.RemoveSignal(signals)

	// The options map is the last argument; add our handle token.
	opts := args[len(args)-1].(map[string]dbus.Variant)
	opts["handle_token"] = dbus.MakeVariant(token)
	if err := p.obj.CallWithContext(ctx, method, 0, args...).Err; err != nil {
		return nil, err
	}
	// The approval dialog may wait for the person at this computer.
	timeout := time.NewTimer(2 * time.Minute)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout.C:
			return nil, errors.New("nobody approved screen sharing on the remote computer")
		case sig := <-signals:
			if sig.Path != path || len(sig.Body) < 2 {
				continue
			}
			code, _ := sig.Body[0].(uint32)
			results, _ := sig.Body[1].(map[string]dbus.Variant)
			switch code {
			case 0:
				return results, nil
			case 1:
				return nil, errors.New("screen sharing was declined on the remote computer")
			default:
				return nil, fmt.Errorf("the desktop portal could not start screen sharing (%s)", method[strings.LastIndex(method, ".")+1:])
			}
		}
	}
}

func (p *portalSession) open(ctx context.Context, cfg Config) (Source, error) {
	res, err := p.request(ctx, ifaceRD+".CreateSession", map[string]dbus.Variant{
		"session_handle_token": dbus.MakeVariant(randToken()),
	})
	if err != nil {
		return nil, err
	}
	handle, _ := res["session_handle"].Value().(string)
	if handle == "" {
		return nil, errors.New("the desktop portal returned no session")
	}
	p.session = dbus.ObjectPath(handle)

	if _, err := p.request(ctx, ifaceSC+".SelectSources", p.session, map[string]dbus.Variant{
		"types":       dbus.MakeVariant(uint32(sourceMonitor)),
		"multiple":    dbus.MakeVariant(false),
		"cursor_mode": dbus.MakeVariant(uint32(cursorEmbedded)),
	}); err != nil {
		return nil, err
	}
	devOpts := map[string]dbus.Variant{
		"types":        dbus.MakeVariant(uint32(deviceKeyboard | devicePointer | deviceTouch)),
		"persist_mode": dbus.MakeVariant(uint32(persistUntilRevoked)),
	}
	if path := tokenPath(); path != "" {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			devOpts["restore_token"] = dbus.MakeVariant(strings.TrimSpace(string(b)))
		}
	}
	if _, err := p.request(ctx, ifaceRD+".SelectDevices", p.session, devOpts); err != nil {
		return nil, err
	}
	res, err = p.request(ctx, ifaceRD+".Start", p.session, "", map[string]dbus.Variant{})
	if err != nil {
		return nil, err
	}
	if tok, ok := res["restore_token"].Value().(string); ok && tok != "" {
		if path := tokenPath(); path != "" {
			_ = os.MkdirAll(filepath.Dir(path), 0o700)
			_ = os.WriteFile(path, []byte(tok), 0o600)
		}
	}
	p.devices, _ = res["devices"].Value().(uint32)
	streams, ok := res["streams"].Value().([][]any)
	if !ok || len(streams) == 0 {
		return nil, errors.New("the desktop portal shared no screen")
	}
	p.stream, _ = streams[0][0].(uint32)
	if props, ok := streams[0][1].(map[string]dbus.Variant); ok {
		if size, ok := props["size"].Value().([]any); ok && len(size) == 2 {
			w, _ := size[0].(int32)
			h, _ := size[1].(int32)
			p.width, p.height = int(w), int(h)
		}
	}
	var fd dbus.UnixFD
	if err := p.obj.CallWithContext(ctx, ifaceSC+".OpenPipeWireRemote", 0, p.session, map[string]dbus.Variant{}).Store(&fd); err != nil {
		return nil, err
	}
	capture := fmt.Sprintf("pipewiresrc fd=%d path=%d do-timestamp=true keepalive-time=1000 always-copy=false", int(fd), p.stream)
	info := SourceInfo{Width: p.width, Height: p.height, Inputs: p.inputs()}
	src, err := startGst(ctx, capture, cfg, info)
	if err != nil {
		_ = os.NewFile(uintptr(fd), "pipewire").Close()
		return nil, err
	}
	src.inject = p.inject
	src.onClose = func() {
		_ = os.NewFile(uintptr(fd), "pipewire").Close()
		p.close()
	}
	return src, nil
}

func (p *portalSession) inputs() []string {
	var in []string
	if p.devices&devicePointer != 0 {
		in = append(in, "pointer")
	}
	if p.devices&deviceKeyboard != 0 {
		in = append(in, "keyboard", "text")
	}
	if p.devices&deviceTouch != 0 {
		in = append(in, "touch")
	}
	return in
}

func (p *portalSession) close() {
	p.once.Do(func() {
		if p.session != "" {
			_ = p.conn.Object(portalDest, p.session).Call(ifaceSession+".Close", 0).Err
		}
		_ = p.conn.Close()
	})
}

func (p *portalSession) pos(x, y uint16) (float64, float64) {
	return float64(x) / 65535 * float64(p.width), float64(y) / 65535 * float64(p.height)
}

var evdevButtons = map[byte]int32{ButtonLeft: 0x110, ButtonRight: 0x111, ButtonMiddle: 0x112, ButtonBack: 0x113, ButtonForward: 0x114}

func (p *portalSession) call(method string, args ...any) error {
	full := append([]any{p.session, map[string]dbus.Variant{}}, args...)
	return p.obj.Call(ifaceRD+"."+method, 0, full...).Err
}

func (p *portalSession) inject(e Event) error {
	switch e.Kind {
	case InPointerMove:
		x, y := p.pos(e.X, e.Y)
		return p.call("NotifyPointerMotionAbsolute", p.stream, x, y)
	case InPointerRel:
		return p.call("NotifyPointerMotion", float64(e.DX), float64(e.DY))
	case InPointerButton:
		x, y := p.pos(e.X, e.Y)
		if err := p.call("NotifyPointerMotionAbsolute", p.stream, x, y); err != nil {
			return err
		}
		return p.call("NotifyPointerButton", evdevButtons[e.Button], uint32(b2u(e.Down)))
	case InWheel:
		// covey-rd/1 wheel values follow evdev (positive dy scrolls up);
		// portal axes follow Wayland (positive scrolls down).
		if e.DY != 0 && e.DY%120 == 0 {
			if err := p.call("NotifyPointerAxisDiscrete", uint32(0), int32(-e.DY/120)); err != nil {
				return err
			}
		} else if e.DY != 0 {
			if err := p.call("NotifyPointerAxis", 0.0, -float64(e.DY)/8); err != nil {
				return err
			}
		}
		if e.DX != 0 {
			return p.call("NotifyPointerAxis", float64(e.DX)/8, 0.0)
		}
		return nil
	case InKey:
		return p.call("NotifyKeyboardKeycode", int32(e.Code), uint32(b2u(e.Down)))
	case InText:
		return p.typeText(e.Text)
	case InTouch:
		x, y := p.pos(e.X, e.Y)
		switch e.Action {
		case TouchDown:
			return p.call("NotifyTouchDown", p.stream, uint32(e.ID), x, y)
		case TouchMove:
			return p.call("NotifyTouchMotion", p.stream, uint32(e.ID), x, y)
		default:
			return p.call("NotifyTouchUp", uint32(e.ID))
		}
	}
	return ErrInputUnsupported
}

// typeText types ASCII through US-layout key codes; the portal has no
// Unicode text method. Other characters are skipped.
func (p *portalSession) typeText(text string) error {
	for _, r := range text {
		code, shift, ok := asciiKey(r)
		if !ok {
			continue
		}
		seq := [][2]int32{{code, 1}, {code, 0}}
		if shift {
			seq = [][2]int32{{keyLeftShift, 1}, {code, 1}, {code, 0}, {keyLeftShift, 0}}
		}
		for _, k := range seq {
			if err := p.call("NotifyKeyboardKeycode", k[0], uint32(k[1])); err != nil {
				return err
			}
		}
	}
	return nil
}
