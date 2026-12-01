//go:build linux && !android

package remotedesk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Minimal DRM/KMS access for the root capture helper: find the scanout
// framebuffer of an active display and export it as dma-buf file
// descriptors. Reading framebuffer handles (GETFB2) needs CAP_SYS_ADMIN,
// which is why only the helper started through sudo does this.

const drmIoctlBase = 'd'

func drmIOWR(nr, size uintptr) uintptr {
	return (3 << 30) | (size << 16) | (drmIoctlBase << 8) | nr
}

func drmIOW(nr, size uintptr) uintptr {
	return (1 << 30) | (size << 16) | (drmIoctlBase << 8) | nr
}

type drmSetClientCap struct{ Capability, Value uint64 }

type drmModeGetPlaneRes struct {
	PlaneIDPtr  uint64
	CountPlanes uint32
	_           uint32
}

type drmModeGetPlane struct {
	PlaneID, CrtcID, FbID, PossibleCrtcs, GammaSize, CountFormatTypes uint32
	FormatTypePtr                                                     uint64
}

type drmModeFBCmd2 struct {
	FbID, Width, Height, PixelFormat, Flags uint32
	Handles, Pitches, Offsets               [4]uint32
	_                                       uint32
	Modifier                                [4]uint64
}

type drmModeCrtc struct {
	SetConnectorsPtr uint64
	CountConnectors  uint32
	CrtcID, FbID     uint32
	X, Y             uint32
	GammaSize        uint32
	ModeValid        uint32
	Mode             [68]byte // struct drm_mode_modeinfo
}

type drmPrimeHandle struct {
	Handle, Flags uint32
	Fd            int32
}

type drmGemClose struct{ Handle, _ uint32 }

var (
	ioctlSetClientCap      = drmIOW(0x0d, unsafe.Sizeof(drmSetClientCap{}))
	ioctlGemClose          = drmIOW(0x09, unsafe.Sizeof(drmGemClose{}))
	ioctlPrimeHandleToFD   = drmIOWR(0x2d, unsafe.Sizeof(drmPrimeHandle{}))
	ioctlModeGetCrtc       = drmIOWR(0xA1, unsafe.Sizeof(drmModeCrtc{}))
	ioctlModeGetPlaneRes   = drmIOWR(0xB5, unsafe.Sizeof(drmModeGetPlaneRes{}))
	ioctlModeGetPlane      = drmIOWR(0xB6, unsafe.Sizeof(drmModeGetPlane{}))
	ioctlModeGetFB2        = drmIOWR(0xCE, unsafe.Sizeof(drmModeFBCmd2{}))
	errNoActiveFramebuffer = errors.New("no display is showing a framebuffer")
)

func drmIoctl(fd int, req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
		if e == unix.EINTR || e == unix.EAGAIN {
			continue
		}
		if e != 0 {
			return e
		}
		return nil
	}
}

// kmsCard is an open DRM device.
type kmsCard struct {
	fd   int
	path string
}

func openKMSCard() (*kmsCard, error) {
	paths, _ := filepath.Glob("/dev/dri/card*")
	var last error = errNoActiveFramebuffer
	for _, p := range paths {
		fd, err := unix.Open(p, unix.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			last = err
			continue
		}
		c := &kmsCard{fd: fd, path: p}
		// Universal planes make primary and cursor planes visible; atomic
		// exposes plane positions (the cursor's CRTC_X/CRTC_Y).
		cap := drmSetClientCap{Capability: 2, Value: 1}
		_ = drmIoctl(fd, ioctlSetClientCap, unsafe.Pointer(&cap))
		cap = drmSetClientCap{Capability: 3, Value: 1}
		_ = drmIoctl(fd, ioctlSetClientCap, unsafe.Pointer(&cap))
		if _, err := c.scanout(0); err == nil {
			return c, nil
		} else {
			last = err
		}
		_ = unix.Close(fd)
	}
	return nil, last
}

func (c *kmsCard) Close() { _ = unix.Close(c.fd) }

// kmsPlane is one plane currently showing a framebuffer.
type kmsPlane struct {
	PlaneID, CrtcID, FbID uint32
	Width, Height         uint32
}

func (c *kmsCard) planes() ([]kmsPlane, error) {
	var res drmModeGetPlaneRes
	if err := drmIoctl(c.fd, ioctlModeGetPlaneRes, unsafe.Pointer(&res)); err != nil {
		return nil, err
	}
	if res.CountPlanes == 0 {
		return nil, nil
	}
	ids := make([]uint32, res.CountPlanes)
	res.PlaneIDPtr = uint64(uintptr(unsafe.Pointer(&ids[0])))
	if err := drmIoctl(c.fd, ioctlModeGetPlaneRes, unsafe.Pointer(&res)); err != nil {
		return nil, err
	}
	var out []kmsPlane
	for _, id := range ids[:min(int(res.CountPlanes), len(ids))] {
		p := drmModeGetPlane{PlaneID: id}
		if err := drmIoctl(c.fd, ioctlModeGetPlane, unsafe.Pointer(&p)); err != nil || p.FbID == 0 || p.CrtcID == 0 {
			continue
		}
		fb := drmModeFBCmd2{FbID: p.FbID}
		if err := drmIoctl(c.fd, ioctlModeGetFB2, unsafe.Pointer(&fb)); err != nil {
			continue
		}
		c.closeHandles(&fb)
		out = append(out, kmsPlane{PlaneID: id, CrtcID: p.CrtcID, FbID: p.FbID, Width: fb.Width, Height: fb.Height})
	}
	return out, nil
}

// scanout returns the largest framebuffer on crtc (0: the largest overall),
// which is the primary plane; cursor and small overlays are skipped.
func (c *kmsCard) scanout(crtc uint32) (kmsPlane, error) {
	ps, err := c.planes()
	if err != nil {
		return kmsPlane{}, err
	}
	var best kmsPlane
	for _, p := range ps {
		if crtc != 0 && p.CrtcID != crtc {
			continue
		}
		if uint64(p.Width)*uint64(p.Height) > uint64(best.Width)*uint64(best.Height) {
			best = p
		}
	}
	if best.FbID == 0 {
		return best, errNoActiveFramebuffer
	}
	return best, nil
}

// kmsFrame describes an exported framebuffer; FDs are owned by the caller.
type kmsFrame struct {
	FbID     uint32   `json:"fb"`
	Width    uint32   `json:"w"`
	Height   uint32   `json:"h"`
	Fourcc   uint32   `json:"fourcc"`
	Modifier uint64   `json:"modifier"`
	Offsets  []uint32 `json:"offsets"`
	Pitches  []uint32 `json:"pitches"`
	FDIndex  []int    `json:"fd_index"` // plane -> index into the sent fds
	FDs      []int    `json:"-"`
}

func (c *kmsCard) closeHandles(fb *drmModeFBCmd2) {
	seen := map[uint32]bool{}
	for _, h := range fb.Handles {
		if h != 0 && !seen[h] {
			seen[h] = true
			arg := drmGemClose{Handle: h}
			_ = drmIoctl(c.fd, ioctlGemClose, unsafe.Pointer(&arg))
		}
	}
}

// export turns framebuffer fbID into dma-buf descriptors.
func (c *kmsCard) export(fbID uint32) (kmsFrame, error) {
	fb := drmModeFBCmd2{FbID: fbID}
	if err := drmIoctl(c.fd, ioctlModeGetFB2, unsafe.Pointer(&fb)); err != nil {
		return kmsFrame{}, fmt.Errorf("read framebuffer: %w", err)
	}
	defer c.closeHandles(&fb)
	if fb.Handles[0] == 0 {
		return kmsFrame{}, errors.New("framebuffer handles are hidden (root is required)")
	}
	f := kmsFrame{FbID: fbID, Width: fb.Width, Height: fb.Height, Fourcc: fb.PixelFormat, Modifier: fb.Modifier[0]}
	byHandle := map[uint32]int{}
	for i := 0; i < 4 && fb.Handles[i] != 0; i++ {
		idx, ok := byHandle[fb.Handles[i]]
		if !ok {
			arg := drmPrimeHandle{Handle: fb.Handles[i], Flags: unix.O_CLOEXEC | unix.O_RDWR}
			if err := drmIoctl(c.fd, ioctlPrimeHandleToFD, unsafe.Pointer(&arg)); err != nil {
				arg.Flags = unix.O_CLOEXEC
				if err := drmIoctl(c.fd, ioctlPrimeHandleToFD, unsafe.Pointer(&arg)); err != nil {
					closeFDs(f.FDs)
					return kmsFrame{}, fmt.Errorf("export framebuffer: %w", err)
				}
			}
			idx = len(f.FDs)
			f.FDs = append(f.FDs, int(arg.Fd))
			byHandle[fb.Handles[i]] = idx
		}
		f.FDIndex = append(f.FDIndex, idx)
		f.Offsets = append(f.Offsets, fb.Offsets[i])
		f.Pitches = append(f.Pitches, fb.Pitches[i])
	}
	return f, nil
}

func closeFDs(fds []int) {
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
}

func fourccString(v uint32) string {
	b := []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
	return string(b)
}

// KMSProbe prints the active scanout and checks that GStreamer can import
// it with each conversion path (diagnostics; needs root).
func KMSProbe(converts ...string) error {
	c, err := openKMSCard()
	if err != nil {
		return err
	}
	defer c.Close()
	ps, _ := c.planes()
	for _, p := range ps {
		fmt.Fprintf(os.Stdout, "plane %d crtc %d fb %d %dx%d\n", p.PlaneID, p.CrtcID, p.FbID, p.Width, p.Height)
	}
	s, err := c.scanout(0)
	if err != nil {
		return err
	}
	f, err := c.export(s.FbID)
	if err != nil {
		return err
	}
	defer closeFDs(f.FDs)
	fmt.Printf("%s: scanout fb %d %dx%d %s modifier 0x%x planes %d offsets %v pitches %v fds %d\n",
		c.path, f.FbID, f.Width, f.Height, fourccString(f.Fourcc), f.Modifier, len(f.Offsets), f.Offsets, f.Pitches, len(f.FDs))
	for _, conv := range converts {
		mean, spread, err := kmsImportCheck(c, conv)
		fmt.Printf("import via %q: mean %.1f variance %.1f err %v\n", conv, mean, spread, err)
	}
	return nil
}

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

const drmObjectPlane = 0xeeeeeeee

var (
	ioctlObjGetProperties = drmIOWR(0xB9, unsafe.Sizeof(drmObjGetProperties{}))
	ioctlGetProperty      = drmIOWR(0xAA, unsafe.Sizeof(drmGetProperty{}))
)

// planeProps returns a plane's property values by name.
func (c *kmsCard) planeProps(plane uint32) map[string]uint64 {
	q := drmObjGetProperties{ObjID: plane, ObjTy: drmObjectPlane}
	if drmIoctl(c.fd, ioctlObjGetProperties, unsafe.Pointer(&q)) != nil || q.CountProps == 0 {
		return nil
	}
	ids := make([]uint32, q.CountProps)
	vals := make([]uint64, q.CountProps)
	q.PropsPtr = uint64(uintptr(unsafe.Pointer(&ids[0])))
	q.ValuesPtr = uint64(uintptr(unsafe.Pointer(&vals[0])))
	if drmIoctl(c.fd, ioctlObjGetProperties, unsafe.Pointer(&q)) != nil {
		return nil
	}
	out := make(map[string]uint64, len(ids))
	for i, id := range ids[:min(int(q.CountProps), len(ids))] {
		gp := drmGetProperty{PropID: id}
		if drmIoctl(c.fd, ioctlGetProperty, unsafe.Pointer(&gp)) != nil {
			continue
		}
		name := gp.Name[:]
		if n := bytesIndexZero(name); n >= 0 {
			name = name[:n]
		}
		out[string(name)] = vals[i]
	}
	return out
}

func bytesIndexZero(b []byte) int {
	for i, v := range b {
		if v == 0 {
			return i
		}
	}
	return -1
}

// kmsCursor is the hardware cursor plane on a CRTC. X and Y are where its
// top-left corner sits (the pointer position minus the hotspot), so a
// viewer that draws the image there needs no hotspot.
type kmsCursor struct {
	X, Y  int32
	FbID  uint32
	W, H  uint32
	Plane uint32
}

// cursor returns the cursor plane on crtc, if one is showing.
func (c *kmsCard) cursor(crtc uint32) (kmsCursor, bool) {
	ps, err := c.planes()
	if err != nil {
		return kmsCursor{}, false
	}
	var best *kmsPlane
	for i := range ps {
		p := &ps[i]
		// The cursor is the small plane; overlays are larger.
		if p.CrtcID != crtc || p.Width > 512 || p.Height > 512 {
			continue
		}
		if best == nil || p.Width*p.Height < best.Width*best.Height {
			best = p
		}
	}
	if best == nil {
		return kmsCursor{}, false
	}
	props := c.planeProps(best.PlaneID)
	x, okX := props["CRTC_X"]
	y, okY := props["CRTC_Y"]
	if !okX || !okY {
		return kmsCursor{}, false
	}
	return kmsCursor{X: int32(x), Y: int32(y), FbID: best.FbID, W: best.Width, H: best.Height, Plane: best.PlaneID}, true
}

// cursorImage reads a linear ARGB8888 cursor framebuffer as straight
// (unpremultiplied) RGBA. Other layouts report false.
func (c *kmsCard) cursorImage(fbID uint32) (w, h int, rgba []byte, ok bool) {
	f, err := c.export(fbID)
	if err != nil {
		return 0, 0, nil, false
	}
	defer closeFDs(f.FDs)
	const fourccARGB8888 = 0x34325241 // AR24
	if f.Fourcc != fourccARGB8888 || f.Modifier != 0 || len(f.FDs) != 1 || len(f.Pitches) != 1 {
		return 0, 0, nil, false
	}
	w, h = int(f.Width), int(f.Height)
	pitch := int(f.Pitches[0])
	size := int(f.Offsets[0]) + pitch*h
	m, err := unix.Mmap(f.FDs[0], 0, size, unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return 0, 0, nil, false
	}
	defer func() { _ = unix.Munmap(m) }()
	rgba = make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		row := m[int(f.Offsets[0])+y*pitch:]
		for x := 0; x < w; x++ {
			b, g, r, a := row[x*4], row[x*4+1], row[x*4+2], row[x*4+3]
			if a != 0 && a != 255 { // stored premultiplied
				r = byte(min(255, int(r)*255/int(a)))
				g = byte(min(255, int(g)*255/int(a)))
				b = byte(min(255, int(b)*255/int(a)))
			}
			o := (y*w + x) * 4
			rgba[o], rgba[o+1], rgba[o+2], rgba[o+3] = r, g, b, a
		}
	}
	return w, h, rgba, true
}
