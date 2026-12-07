//go:build linux && !android

package remotedesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// linux-kms-v1 captures the display directly from the kernel (KMS) for
// hosts where the agent's user may use root through passwordless sudo, or
// where the agent runs as root. A small helper started through sudo reads
// the scanout framebuffer handles (CAP_SYS_ADMIN) and passes dma-buf
// descriptors to the unprivileged agent over a private socket; it also
// owns the uinput pointer and keyboard. The agent imports frames with GL
// (any modifier Mesa can scan out) and encodes with VA-API as usual.
//
// No portal dialog is needed, it works under any compositor and at the
// lock screen, and frames are sent only when the compositor flips a new
// framebuffer. The hardware cursor plane is not captured; viewers draw
// their own pointer (Hello.LocalCursor).

const kmsHelperArg = "desktop-kms-helper"

func init() {
	Register(BackendSpec{
		ID:        "linux-kms-v1",
		Priority:  110,
		Available: kmsAvailable,
		New:       func() Backend { return kmsBackend{} },
	})
}

var kmsAvail struct {
	sync.Mutex
	at  time.Time
	err error
}

func kmsAvailable() error {
	kmsAvail.Lock()
	defer kmsAvail.Unlock()
	if time.Since(kmsAvail.at) < 30*time.Second {
		return kmsAvail.err
	}
	kmsAvail.at = time.Now()
	kmsAvail.err = kmsCheck()
	return kmsAvail.err
}

func kmsCheck() error {
	if os.Getenv("COVEY_DESKTOP_NO_ROOT") == "1" {
		return errors.New("root capture is turned off (COVEY_DESKTOP_NO_ROOT)")
	}
	a, err := loadGst()
	if err != nil {
		return err
	}
	for _, e := range []string{"appsrc", "glupload", "glcolorconvert", "glcolorscale", "gldownload"} {
		if !a.has(e) {
			return fmt.Errorf("GStreamer element %s is missing (gst-plugins-base with OpenGL)", e)
		}
	}
	if _, err := loadGstDmabuf(); err != nil {
		return err
	}
	if _, err := pickEncoder(a); err != nil {
		return err
	}
	// Plane state is readable without privileges; only the framebuffer
	// contents need the helper.
	c, err := openKMSCardForPlanes()
	if err != nil {
		return err
	}
	c.Close()
	if _, err := kmsHelperPath(); err != nil {
		return err
	}
	if os.Geteuid() != 0 && !passwordlessSudo() {
		return errors.New("root capture needs passwordless sudo for this user")
	}
	return nil
}

var sudoCheck struct {
	sync.Mutex
	at time.Time
	ok bool
}

// passwordlessSudo reports whether `sudo -n` works. Every paired device that
// checks this computer's capabilities reaches here, and each sudo call writes
// a PAM session to the system journal, so the answer is kept for ten minutes.
func passwordlessSudo() bool {
	sudoCheck.Lock()
	defer sudoCheck.Unlock()
	if !sudoCheck.at.IsZero() && time.Since(sudoCheck.at) < 10*time.Minute {
		return sudoCheck.ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sudoCheck.ok = exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil
	sudoCheck.at = time.Now()
	return sudoCheck.ok
}

// kmsHelperNames are the Covey core binaries that implement the helper
// subcommand (bridge-agent is the name installs used before the rename).
var kmsHelperNames = []string{"covey-core", "bridge-agent"}

// kmsHelperPath finds the Covey core binary that implements the helper
// subcommand. Only that binary may be started, so another program using
// this package can never re-run itself as root.
func kmsHelperPath() (string, error) {
	if p := os.Getenv("COVEY_KMS_HELPER"); p != "" {
		return p, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	for _, name := range kmsHelperNames {
		if strings.HasPrefix(filepath.Base(exe), name) {
			return exe, nil
		}
	}
	for _, name := range kmsHelperNames {
		sibling := filepath.Join(filepath.Dir(exe), name)
		if st, err := os.Stat(sibling); err == nil && st.Mode().IsRegular() {
			return sibling, nil
		}
	}
	return "", errors.New("the covey-core capture helper was not found")
}

// openKMSCardForPlanes opens the first card with an active plane, without
// exporting anything (works unprivileged).
func openKMSCardForPlanes() (*kmsCard, error) {
	paths, _ := filepath.Glob("/dev/dri/card*")
	for _, p := range paths {
		fd, err := unix.Open(p, unix.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		c := &kmsCard{fd: fd, path: p}
		cap := drmSetClientCap{Capability: 2, Value: 1}
		_ = drmIoctl(fd, ioctlSetClientCap, unsafe.Pointer(&cap))
		if ps, err := c.planes(); err == nil && len(ps) > 0 {
			return c, nil
		}
		c.Close()
	}
	return nil, errNoActiveFramebuffer
}

// kmsMsg travels between agent and helper; frames carry descriptors.
type kmsMsg struct {
	T      string    `json:"t"` // frame | err (helper); next | in | fps (agent)
	Frame  *kmsFrame `json:"frame,omitempty"`
	Cursor *Cursor   `json:"cursor,omitempty"`
	Err    string    `json:"err,omitempty"`
	In     []byte    `json:"in,omitempty"` // EncodeInput payload
	FPS    int       `json:"fps,omitempty"`
}

func sendKMS(c *net.UnixConn, m kmsMsg, fds []int) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	_, _, err = c.WriteMsgUnix(b, oob, nil)
	return err
}

func recvKMS(c *net.UnixConn) (kmsMsg, []int, error) {
	buf := make([]byte, 64<<10)
	oob := make([]byte, unix.CmsgSpace(8*4))
	n, oobn, _, _, err := c.ReadMsgUnix(buf, oob)
	if err != nil {
		return kmsMsg{}, nil, err
	}
	var fds []int
	if oobn > 0 {
		msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
		if err == nil {
			for _, m := range msgs {
				if got, err := unix.ParseUnixRights(&m); err == nil {
					fds = append(fds, got...)
				}
			}
		}
	}
	if n == 0 {
		closeFDs(fds)
		return kmsMsg{}, nil, errors.New("helper closed the connection")
	}
	var m kmsMsg
	if err := json.Unmarshal(buf[:n], &m); err != nil {
		closeFDs(fds)
		return kmsMsg{}, nil, err
	}
	return m, fds, nil
}

// HelperMain runs a privileged helper subcommand when args name one. It
// reports whether args were handled.
func HelperMain(args []string) (bool, error) {
	if len(args) == 0 || args[0] != kmsHelperArg {
		return false, nil
	}
	return true, runKMSHelper(args[1:])
}

func runKMSHelper(args []string) error {
	fs := flag.NewFlagSet(kmsHelperArg, flag.ContinueOnError)
	socket := fs.String("socket", "", "agent socket")
	fps := fs.Int("fps", 30, "maximum frame rate")
	probe := fs.Bool("probe", false, "print the scanout and exit")
	probeInput := fs.Bool("probe-input", false, "create the input devices, check them and exit")
	withInput := fs.Bool("input", false, "create the input devices now (the session may control)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *probe {
		return KMSProbe()
	}
	if *probeInput {
		if err := UinputSelfTest(); err != nil {
			return err
		}
		fmt.Println("remote input devices: ok")
		return nil
	}
	if os.Geteuid() != 0 {
		return errors.New("the capture helper must run as root")
	}
	conn, err := net.DialUnix("unixpacket", nil, &net.UnixAddr{Name: *socket, Net: "unixpacket"})
	if err != nil {
		return err
	}
	defer conn.Close()
	card, err := openKMSCard()
	if err != nil {
		_ = sendKMS(conn, kmsMsg{T: "err", Err: err.Error()}, nil)
		return err
	}
	defer card.Close()

	credits := make(chan struct{}, 1)
	credits <- struct{}{}
	rate := make(chan int, 1)
	done := make(chan error, 1)
	var input *uinputInput
	defer func() {
		if input != nil {
			input.Close()
		}
	}()
	// A new input device takes the compositor a moment to pick up; create
	// them before the first frame so the viewer's first click is not lost.
	if *withInput {
		if input, err = newUinputInput(); err != nil {
			_ = sendKMS(conn, kmsMsg{T: "err", Err: "remote input: " + err.Error()}, nil)
		}
	}
	inputs := make(chan []byte, 256)
	go func() {
		for {
			m, fds, err := recvKMS(conn)
			closeFDs(fds)
			if err != nil {
				done <- err
				close(inputs)
				return
			}
			switch m.T {
			case "next":
				select {
				case credits <- struct{}{}:
				default:
				}
			case "fps":
				select {
				case rate <- m.FPS:
				default:
				}
			case "in":
				select {
				case inputs <- m.In:
				default: // overloaded; drop rather than block frames
				}
			}
		}
	}()
	// Input runs on its own goroutine so frame export never delays it.
	go func() {
		for p := range inputs {
			e, err := DecodeInput(p)
			if err != nil {
				continue
			}
			if input == nil {
				if input, err = newUinputInput(); err != nil {
					_ = sendKMS(conn, kmsMsg{T: "err", Err: "remote input: " + err.Error()}, nil)
					return
				}
				time.Sleep(500 * time.Millisecond) // let the compositor add it
			}
			_ = input.Inject(e)
		}
	}()

	interval := time.Second / time.Duration(max(1, min(*fps, 60)))
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var lastFB uint32
	var lastSent time.Time
	var crtc uint32
	var screenW, screenH int
	var cursor cursorTracker
	for {
		select {
		case err := <-done:
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return nil
		case f := <-rate:
			tick.Reset(time.Second / time.Duration(max(1, min(f, 60))))
		case <-tick.C:
		}
		if crtc != 0 {
			if m, changed := cursor.poll(card, crtc, screenW, screenH); changed {
				if sendKMS(conn, m, nil) != nil {
					return nil
				}
			}
		}
		select {
		case <-credits:
		default:
			continue // the agent is still encoding the previous frame
		}
		plane, err := card.scanout(crtc)
		if err != nil {
			// Display off or switching modes: try again shortly.
			credits <- struct{}{}
			continue
		}
		crtc, screenW, screenH = plane.CrtcID, int(plane.Width), int(plane.Height)
		// Frames only when the compositor flipped, plus a 1 s keepalive.
		if plane.FbID == lastFB && time.Since(lastSent) < time.Second {
			credits <- struct{}{}
			continue
		}
		f, err := card.export(plane.FbID)
		if err != nil {
			credits <- struct{}{}
			continue
		}
		err = sendKMS(conn, kmsMsg{T: "frame", Frame: &f}, f.FDs)
		closeFDs(f.FDs)
		if err != nil {
			return nil
		}
		lastFB, lastSent = plane.FbID, time.Now()
	}
}

// cursorTracker reports the hardware cursor when it moves, hides or
// changes shape.
type cursorTracker struct {
	last    Cursor
	known   bool
	fb      uint32
	imgHash uint64
}

func (t *cursorTracker) poll(card *kmsCard, crtc uint32, sw, sh int) (kmsMsg, bool) {
	cur, visible := card.cursor(crtc)
	next := Cursor{Visible: visible, X: cur.X, Y: cur.Y, ScreenW: sw, ScreenH: sh, Serial: t.last.Serial}
	if !visible {
		next.X, next.Y = t.last.X, t.last.Y
	}
	if visible && cur.FbID != t.fb {
		t.fb = cur.FbID
		if w, h, rgba, ok := card.cursorImage(cur.FbID); ok {
			if hash := fnv64(rgba); hash != t.imgHash || !t.known {
				t.imgHash = hash
				if png, err := encodePNG(w, h, rgba); err == nil {
					next.Serial++
					next.PNG = png
				}
			}
		}
	}
	changed := !t.known || next.PNG != nil || next.Visible != t.last.Visible ||
		(next.Visible && (next.X != t.last.X || next.Y != t.last.Y)) ||
		next.ScreenW != t.last.ScreenW || next.ScreenH != t.last.ScreenH
	t.known = true
	png := next.PNG
	next.PNG = nil
	t.last = next
	next.PNG = png
	return kmsMsg{T: "cursor", Cursor: &next}, changed
}

func fnv64(b []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, v := range b {
		h ^= uint64(v)
		h *= 1099511628211
	}
	return h
}

func encodePNG(w, h int, rgba []byte) ([]byte, error) {
	img := &image.NRGBA{Pix: rgba, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type kmsBackend struct{}

func (kmsBackend) ID() string { return "linux-kms-v1" }

func (kmsBackend) Open(ctx context.Context, cfg Config) (Source, error) {
	dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "covey-kms-")
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(dir, "helper.sock")
	ln, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: sock, Net: "unixpacket"})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	helper, err := kmsHelperPath()
	if err != nil {
		ln.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	helperArgs := []string{kmsHelperArg, "--socket", sock, "--fps", fmt.Sprint(cfg.FPS)}
	if cfg.InputMode != "view" { // Sanitize already applied the access level
		helperArgs = append(helperArgs, "--input")
	}
	var cmd *exec.Cmd
	if os.Geteuid() == 0 {
		cmd = exec.Command(helper, helperArgs...)
	} else {
		cmd = exec.Command("sudo", append([]string{"-n", "--", helper}, helperArgs...)...)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		ln.Close()
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("start the capture helper: %w", err)
	}
	cleanup := func() {
		ln.Close()
		_ = cmd.Process.Kill() // sudo forwards the signal to the helper
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
	}
	_ = ln.SetDeadline(time.Now().Add(10 * time.Second))
	conn, err := ln.AcceptUnix()
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("the capture helper did not start: %s", strings.TrimSpace(stderr.String()))
	}
	// Only root (the helper) may feed frames to this session.
	if raw, err := conn.SyscallConn(); err == nil {
		var cred *unix.Ucred
		_ = raw.Control(func(fd uintptr) { cred, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
		if cred == nil || cred.Uid != 0 {
			conn.Close()
			cleanup()
			return nil, errors.New("unexpected process on the capture helper socket")
		}
	}
	_ = os.Remove(sock) // connected; nobody else may join
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	first, fds, err := recvKMS(conn)
	if err != nil || first.T != "frame" || first.Frame == nil {
		closeFDs(fds)
		conn.Close()
		cleanup()
		if first.Err != "" {
			return nil, errors.New(first.Err)
		}
		return nil, fmt.Errorf("no frame from the capture helper: %v", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	f := *first.Frame
	f.FDs = fds

	// Encoded size: a requested height (or width) keeps the aspect ratio.
	w, h := int(f.Width), int(f.Height)
	switch {
	case cfg.Height > 0 && cfg.Height < h:
		w, h = w*cfg.Height/h, cfg.Height
	case cfg.Width > 0 && cfg.Width < w:
		w, h = cfg.Width, h*cfg.Width/w
	}
	w, h = w&^1, h&^1
	cfg.Width, cfg.Height = w, h
	setGLHeadless()
	capture := fmt.Sprintf("appsrc name=src is-live=true format=time do-timestamp=true max-buffers=2 leaky-type=downstream caps=\"%s\" ! "+
		"glupload ! glcolorconvert ! glcolorscale ! video/x-raw(memory:GLMemory),format=RGBA,width=%d,height=%d ! "+
		"glcolorconvert ! video/x-raw(memory:GLMemory),format=NV12 ! gldownload ! video/x-raw,format=NV12",
		dmabufCaps(f, cfg.FPS), w, h)
	info := SourceInfo{Width: int(f.Width), Height: int(f.Height),
		Inputs: []string{"pointer", "keyboard", "text", "touch"}, LocalCursor: true}
	g, err := startGst(ctx, capture, cfg, info)
	if err != nil {
		closeFDs(f.FDs)
		conn.Close()
		cleanup()
		return nil, err
	}
	d, _ := loadGstDmabuf()
	src := g.api.binGetByName(g.pipe, "src")
	s := &kmsSource{gstSource: g, conn: conn, src: src, dma: d, cursors: make(chan Cursor, 8),
		mode: kmsFrame{Width: f.Width, Height: f.Height, Fourcc: f.Fourcc, Modifier: f.Modifier}}
	g.inject = s.inject
	g.onClose = func() {
		conn.Close()
		cleanup()
		if src != nil {
			g.api.objectUnref(src)
		}
	}
	if err := d.pushDmabuf(src, f); err != nil {
		_ = g.Close()
		return nil, err
	}
	_ = sendKMS(conn, kmsMsg{T: "next"}, nil)
	go s.feed()
	return withDesktopExtras(s, cfg), nil
}

type kmsSource struct {
	*gstSource
	conn    *net.UnixConn
	src     unsafe.Pointer
	dma     *gstDmabufAPI
	mode    kmsFrame // size and layout the pipeline was built for
	cursors chan Cursor
	wmu     sync.Mutex
}

// feed pushes helper frames into the pipeline, one at a time.
func (s *kmsSource) feed() {
	for {
		m, fds, err := recvKMS(s.conn)
		if err != nil {
			s.setErr(errors.New("the capture helper stopped"))
			s.stopPipeline()
			return
		}
		switch {
		case m.T == "err":
			closeFDs(fds)
			s.setErr(errors.New(m.Err))
			if !strings.HasPrefix(m.Err, "remote input:") {
				s.stopPipeline()
				return
			}
		case m.T == "cursor" && m.Cursor != nil:
			closeFDs(fds)
			select {
			case s.cursors <- *m.Cursor:
			default:
				// The session is slow: keep the newest position but
				// never lose a shape.
				if m.Cursor.PNG != nil {
					s.cursors <- *m.Cursor
				}
			}
		case m.T == "frame" && m.Frame != nil:
			f := *m.Frame
			f.FDs = fds
			if f.Width != s.mode.Width || f.Height != s.mode.Height || f.Fourcc != s.mode.Fourcc || f.Modifier != s.mode.Modifier {
				closeFDs(fds)
				s.setErr(errors.New("the screen mode changed; reconnect to continue"))
				s.stopPipeline()
				return
			}
			if err := s.dma.pushDmabuf(s.src, f); err != nil {
				s.setErr(err)
				s.stopPipeline()
				return
			}
			s.send(kmsMsg{T: "next"})
		default:
			closeFDs(fds)
		}
	}
}

func (s *kmsSource) CursorUpdates() <-chan Cursor { return s.cursors }

// stopPipeline ends the stream so the session reports the error.
func (s *kmsSource) stopPipeline() {
	if s.src != nil {
		s.dma.endOfStream(s.src)
	}
}

func (s *kmsSource) send(m kmsMsg) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = sendKMS(s.conn, m, nil)
}

func (s *kmsSource) inject(e Event) error {
	p := EncodeInput(e)
	if p == nil {
		return ErrInputUnsupported
	}
	s.send(kmsMsg{T: "in", In: p})
	return nil
}

var glEnvOnce sync.Once

// setGLHeadless makes GStreamer GL use a surfaceless EGL context, so the
// agent needs no display connection. The C environment is changed through
// glib because Go's os.Setenv does not reach it without cgo.
func setGLHeadless() {
	glEnvOnce.Do(func() {
		lib, err := dlopen("libglib-2.0.so.0")
		if err != nil {
			return
		}
		var setenv func(name, value string, overwrite bool) bool
		if register(&setenv, lib, "g_setenv") != nil {
			return
		}
		if os.Getenv("GST_GL_WINDOW") == "" {
			setenv("GST_GL_WINDOW", "surfaceless", false)
		}
		if os.Getenv("GST_GL_PLATFORM") == "" {
			setenv("GST_GL_PLATFORM", "egl", false)
		}
	})
}
