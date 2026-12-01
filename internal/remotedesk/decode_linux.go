//go:build linux && !android

package remotedesk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Shared-memory frame layout read by the Linux app's texture:
//
//	0  magic "DBRD"     4  version (1)
//	8  width            12 height (pixels, RGBA, stride = width*4)
//	16 front buffer index (0 or 1)
//	20 sequence (incremented after each complete frame)
//	64 buffer 0, then buffer 1, each width*height*4 bytes
//
// The writer fills the back buffer, then publishes it by storing the front
// index and bumping the sequence, so the reader never sees a half-written
// frame unless it is two frames behind.
const (
	shmHeader  = 64
	shmMaxSide = 7680
)

// decoderAPI holds the extra GStreamer calls used for decoding.
type decoderAPI struct {
	bufferNewAllocate func(alloc unsafe.Pointer, size uint64, params unsafe.Pointer) unsafe.Pointer
	bufferFill        func(buf unsafe.Pointer, offset uint64, src unsafe.Pointer, size uint64) uint64
	appSrcPushBuffer  func(src, buf unsafe.Pointer) int32
	sampleGetCaps     func(sample unsafe.Pointer) unsafe.Pointer
	capsGetStructure  func(caps unsafe.Pointer, index uint32) unsafe.Pointer
	structureGetInt   func(s unsafe.Pointer, field string, out *int32) bool
}

var (
	decOnce sync.Once
	decAPI  *decoderAPI
	decErr  error
)

func loadDecoder() (*gstAPI, *decoderAPI, error) {
	a, err := loadGst()
	if err != nil {
		return nil, nil, err
	}
	decOnce.Do(func() {
		d := &decoderAPI{}
		core, err := dlopen("libgstreamer-1.0.so.0")
		if err != nil {
			decErr = err
			return
		}
		app, err := dlopen("libgstapp-1.0.so.0")
		if err != nil {
			decErr = err
			return
		}
		for _, r := range []struct {
			fn   any
			lib  uintptr
			name string
		}{
			{&d.bufferNewAllocate, core, "gst_buffer_new_allocate"},
			{&d.bufferFill, core, "gst_buffer_fill"},
			{&d.appSrcPushBuffer, app, "gst_app_src_push_buffer"},
			{&d.sampleGetCaps, core, "gst_sample_get_caps"},
			{&d.capsGetStructure, core, "gst_caps_get_structure"},
			{&d.structureGetInt, core, "gst_structure_get_int"},
		} {
			if err := register(r.fn, r.lib, r.name); err != nil {
				decErr = err
				return
			}
		}
		decAPI = d
	})
	return a, decAPI, decErr
}

// ShmRenderer decodes H.264 access units into a shared-memory RGBA frame.
type ShmRenderer struct {
	a      *gstAPI
	d      *decoderAPI
	pipe   unsafe.Pointer
	src    unsafe.Pointer
	sink   unsafe.Pointer
	bus    unsafe.Pointer
	file   *os.File
	mem    []byte
	w, h   int
	seq    uint32
	front  uint32
	frames chan [3]uint32 // seq, width, height
	stop   chan struct{}
	done   chan struct{}
	err    error
	mu     sync.Mutex
}

// NewShmRenderer creates (or truncates) path and starts a decoder that
// prefers VA-API hardware decoding through decodebin.
func NewShmRenderer(path string) (*ShmRenderer, error) {
	a, d, err := loadDecoder()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	desc := "appsrc name=src is-live=true format=time do-timestamp=true " +
		"caps=video/x-h264,stream-format=byte-stream,alignment=au ! h264parse ! decodebin ! " +
		"videoconvert ! video/x-raw,format=RGBA ! appsink name=sink sync=false max-buffers=1 drop=true"
	var gerr unsafe.Pointer
	pipe := a.parseLaunch(desc, &gerr)
	if msg := a.takeError(gerr); msg != "" || pipe == nil {
		_ = f.Close()
		return nil, fmt.Errorf("could not build the decoder: %s", msg)
	}
	r := &ShmRenderer{a: a, d: d, pipe: pipe, file: f, frames: make(chan [3]uint32, 2),
		stop: make(chan struct{}), done: make(chan struct{})}
	r.src = a.binGetByName(pipe, "src")
	r.sink = a.binGetByName(pipe, "sink")
	r.bus = a.getBus(pipe)
	if a.setState(pipe, gstStatePlaying) == 0 {
		r.release()
		return nil, errors.New("the decoder did not start")
	}
	go r.loop()
	return r, nil
}

// Push queues one encoded access unit.
func (r *ShmRenderer) Push(au []byte) error {
	if len(au) == 0 {
		return nil
	}
	buf := r.d.bufferNewAllocate(nil, uint64(len(au)), nil)
	if buf == nil {
		return errors.New("decoder buffer allocation failed")
	}
	r.d.bufferFill(buf, 0, unsafe.Pointer(&au[0]), uint64(len(au)))
	if ret := r.d.appSrcPushBuffer(r.src, buf); ret != 0 { // GST_FLOW_OK
		return fmt.Errorf("decoder refused data (%d)", ret)
	}
	return nil
}

// Frames reports each published frame as (sequence, width, height).
func (r *ShmRenderer) Frames() <-chan [3]uint32 { return r.frames }

func (r *ShmRenderer) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *ShmRenderer) loop() {
	defer close(r.done)
	defer close(r.frames)
	a := r.a
	for {
		select {
		case <-r.stop:
			return
		default:
		}
		if msg := a.busPop(r.bus, 0, gstMsgError); msg != nil {
			var gerr, debug unsafe.Pointer
			a.parseError(msg, &gerr, &debug)
			text := a.takeError(gerr)
			if debug != nil {
				a.free(debug)
			}
			a.miniObjectUnref(msg)
			r.mu.Lock()
			r.err = fmt.Errorf("decoder: %s", text)
			r.mu.Unlock()
			return
		}
		sample := a.appSinkTryPullSample(r.sink, uint64(100*time.Millisecond))
		if sample == nil {
			continue
		}
		var w, h int32
		if caps := r.d.sampleGetCaps(sample); caps != nil {
			if st := r.d.capsGetStructure(caps, 0); st != nil {
				r.d.structureGetInt(st, "width", &w)
				r.d.structureGetInt(st, "height", &h)
			}
		}
		buf := a.sampleGetBuffer(sample)
		size := a.bufferGetSize(buf)
		if w > 0 && h > 0 && w <= shmMaxSide && h <= shmMaxSide && size >= uint64(w)*uint64(h)*4 {
			if err := r.ensure(int(w), int(h)); err == nil {
				back := 1 - r.front
				frame := uint64(w) * uint64(h) * 4
				off := shmHeader + uint64(back)*frame
				a.bufferExtract(buf, 0, unsafe.Pointer(&r.mem[off]), frame)
				r.front = back
				r.seq++
				binary.LittleEndian.PutUint32(r.mem[16:], r.front)
				binary.LittleEndian.PutUint32(r.mem[20:], r.seq)
				select {
				case r.frames <- [3]uint32{r.seq, uint32(w), uint32(h)}:
				default: // the app is behind; it reads the newest frame anyway
				}
			}
		}
		a.miniObjectUnref(sample)
	}
}

// ensure sizes and maps the file for w×h.
func (r *ShmRenderer) ensure(w, h int) error {
	if w == r.w && h == r.h && r.mem != nil {
		return nil
	}
	if r.mem != nil {
		_ = syscall.Munmap(r.mem)
		r.mem = nil
	}
	size := shmHeader + 2*w*h*4
	if err := r.file.Truncate(int64(size)); err != nil {
		return err
	}
	mem, err := syscall.Mmap(int(r.file.Fd()), 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	copy(mem[0:4], "DBRD")
	binary.LittleEndian.PutUint32(mem[4:], 1)
	binary.LittleEndian.PutUint32(mem[8:], uint32(w))
	binary.LittleEndian.PutUint32(mem[12:], uint32(h))
	r.mem, r.w, r.h, r.front = mem, w, h, 1
	return nil
}

func (r *ShmRenderer) Close() {
	select {
	case <-r.stop:
		return
	default:
	}
	close(r.stop)
	<-r.done
	r.release()
}

func (r *ShmRenderer) release() {
	a := r.a
	a.setState(r.pipe, gstStateNull)
	for _, o := range []unsafe.Pointer{r.src, r.sink, r.bus, r.pipe} {
		if o != nil {
			a.objectUnref(o)
		}
	}
	if r.mem != nil {
		_ = syscall.Munmap(r.mem)
	}
	// The viewer keeps its own mapping; removing the name here also cleans
	// up when the app died without closing the session.
	_ = os.Remove(r.file.Name())
	_ = r.file.Close()
}
