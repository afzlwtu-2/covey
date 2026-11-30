//go:build linux && !android

package remotedesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// GStreamer is loaded at runtime with purego, so the agent keeps building
// without cgo and runs on systems without GStreamer (remote desktop is then
// reported as unavailable instead of failing to start).

type gstAPI struct {
	init                 func(argc, argv unsafe.Pointer)
	parseLaunch          func(desc string, err *unsafe.Pointer) unsafe.Pointer
	setState             func(elem unsafe.Pointer, state int32) int32
	binGetByName         func(bin unsafe.Pointer, name string) unsafe.Pointer
	sendEvent            func(elem, event unsafe.Pointer) bool
	getBus               func(elem unsafe.Pointer) unsafe.Pointer
	busPop               func(bus unsafe.Pointer, timeout uint64, types int32) unsafe.Pointer
	parseError           func(msg unsafe.Pointer, gerr *unsafe.Pointer, debug *unsafe.Pointer)
	miniObjectUnref      func(obj unsafe.Pointer)
	objectUnref          func(obj unsafe.Pointer)
	bufferGetSize        func(buf unsafe.Pointer) uint64
	bufferExtract        func(buf unsafe.Pointer, offset uint64, dest unsafe.Pointer, size uint64) uint64
	sampleGetBuffer      func(sample unsafe.Pointer) unsafe.Pointer
	factoryFind          func(name string) unsafe.Pointer
	appSinkTryPullSample func(sink unsafe.Pointer, timeout uint64) unsafe.Pointer
	forceKeyUnit         func(runningTime uint64, allHeaders bool, count uint32) unsafe.Pointer
	valueInit            func(v unsafe.Pointer, gtype uint64) unsafe.Pointer
	valueSetUint         func(v unsafe.Pointer, n uint32)
	valueUnset           func(v unsafe.Pointer)
	setProperty          func(obj unsafe.Pointer, name string, v unsafe.Pointer)
	errorFree            func(err unsafe.Pointer)
	free                 func(p unsafe.Pointer)
}

const (
	gstStateNull    = 1
	gstStatePlaying = 4
	gstMsgEOS       = 1 << 0
	gstMsgError     = 1 << 1
	gstClockNone    = ^uint64(0)
	gTypeUint       = 7 << 2
)

var (
	gstOnce sync.Once
	gst     *gstAPI
	gstErr  error
)

func loadGst() (*gstAPI, error) {
	gstOnce.Do(func() {
		open := func(names ...string) (uintptr, error) {
			var last error
			for _, n := range names {
				h, err := purego.Dlopen(n, purego.RTLD_NOW|purego.RTLD_GLOBAL)
				if err == nil {
					return h, nil
				}
				last = err
			}
			return 0, last
		}
		core, err := open("libgstreamer-1.0.so.0")
		if err != nil {
			gstErr = errors.New("GStreamer is not installed (libgstreamer-1.0)")
			return
		}
		app, err := open("libgstapp-1.0.so.0")
		if err != nil {
			gstErr = errors.New("GStreamer app library is missing (gst-plugins-base)")
			return
		}
		video, err := open("libgstvideo-1.0.so.0")
		if err != nil {
			gstErr = errors.New("GStreamer video library is missing (gst-plugins-base)")
			return
		}
		gobj, err := open("libgobject-2.0.so.0")
		if err != nil {
			gstErr = err
			return
		}
		glib, err := open("libglib-2.0.so.0")
		if err != nil {
			gstErr = err
			return
		}
		a := &gstAPI{}
		reg := func(fn any, lib uintptr, name string) {
			if gstErr == nil {
				if _, err := purego.Dlsym(lib, name); err != nil {
					gstErr = fmt.Errorf("GStreamer symbol %s is missing", name)
					return
				}
				purego.RegisterLibFunc(fn, lib, name)
			}
		}
		reg(&a.init, core, "gst_init")
		reg(&a.parseLaunch, core, "gst_parse_launch")
		reg(&a.setState, core, "gst_element_set_state")
		reg(&a.binGetByName, core, "gst_bin_get_by_name")
		reg(&a.sendEvent, core, "gst_element_send_event")
		reg(&a.getBus, core, "gst_element_get_bus")
		reg(&a.busPop, core, "gst_bus_timed_pop_filtered")
		reg(&a.parseError, core, "gst_message_parse_error")
		reg(&a.miniObjectUnref, core, "gst_mini_object_unref")
		reg(&a.objectUnref, core, "gst_object_unref")
		reg(&a.bufferGetSize, core, "gst_buffer_get_size")
		reg(&a.bufferExtract, core, "gst_buffer_extract")
		reg(&a.sampleGetBuffer, core, "gst_sample_get_buffer")
		reg(&a.factoryFind, core, "gst_element_factory_find")
		reg(&a.appSinkTryPullSample, app, "gst_app_sink_try_pull_sample")
		reg(&a.forceKeyUnit, video, "gst_video_event_new_upstream_force_key_unit")
		reg(&a.valueInit, gobj, "g_value_init")
		reg(&a.valueSetUint, gobj, "g_value_set_uint")
		reg(&a.valueUnset, gobj, "g_value_unset")
		reg(&a.setProperty, gobj, "g_object_set_property")
		reg(&a.errorFree, glib, "g_error_free")
		reg(&a.free, glib, "g_free")
		if gstErr != nil {
			return
		}
		a.init(nil, nil)
		gst = a
	})
	return gst, gstErr
}

func (a *gstAPI) has(element string) bool {
	f := a.factoryFind(element)
	if f == nil {
		return false
	}
	a.objectUnref(f)
	return true
}

// cString copies a NUL-terminated C string.
func cString(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	var b []byte
	for i := 0; i < 64<<10; i++ {
		c := *(*byte)(unsafe.Add(p, i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

// gError reads GError.message (domain uint32, code int32, then the pointer).
func (a *gstAPI) takeError(gerr unsafe.Pointer) string {
	if gerr == nil {
		return ""
	}
	msg := cString(*(*unsafe.Pointer)(unsafe.Add(gerr, 8)))
	a.errorFree(gerr)
	return msg
}

// h264Encoder describes how to configure one GStreamer H.264 encoder for
// low-latency screen content.
type h264Encoder struct {
	element  string
	props    func(kbps, fps int) string
	bitScale uint32 // multiplier from kbps to the element's bitrate unit
}

var h264Encoders = []h264Encoder{
	// VBR with the bitrate as a ceiling: simple or static content costs far
	// less than the cap (measured 211 kbps against 4.8 Mbps for CBR on a
	// moving 720p60 test pattern), while busy screens may use the full cap.
	{"vah264lpenc", func(k, fps int) string {
		return fmt.Sprintf("rate-control=vbr target-percentage=50 bitrate=%d cpb-size=%d key-int-max=%d b-frames=0 ref-frames=1 target-usage=7", k, max(k/8, 64), fps*10)
	}, 1},
	{"vah264enc", func(k, fps int) string {
		return fmt.Sprintf("rate-control=vbr target-percentage=50 bitrate=%d cpb-size=%d key-int-max=%d b-frames=0 ref-frames=1 target-usage=7", k, max(k/8, 64), fps*10)
	}, 1},
	{"x264enc", func(k, fps int) string {
		return fmt.Sprintf("tune=zerolatency speed-preset=ultrafast bitrate=%d vbv-buf-capacity=150 key-int-max=%d bframes=0", k, fps*10)
	}, 1},
	{"openh264enc", func(k, fps int) string {
		return fmt.Sprintf("usage-type=screen rate-control=bitrate complexity=low bitrate=%d gop-size=%d", k*1000, fps*10)
	}, 1000},
}

// pickEncoder returns the first available encoder, preferring hardware.
func pickEncoder(a *gstAPI) (h264Encoder, error) {
	for _, e := range h264Encoders {
		if a.has(e.element) {
			return e, nil
		}
	}
	return h264Encoder{}, errors.New("no H.264 encoder found (install gst-plugin-va, x264 or openh264)")
}

// gstSource runs one capture → encode pipeline ending in an appsink.
type gstSource struct {
	api     *gstAPI
	pipe    unsafe.Pointer
	enc     unsafe.Pointer
	sink    unsafe.Pointer
	bus     unsafe.Pointer
	encoder h264Encoder
	info    SourceInfo
	frames  chan Frame
	stop    chan struct{}
	done    chan struct{}
	start   time.Time
	inject  func(Event) error
	onClose func()

	mu     sync.Mutex
	err    error
	closed bool
}

// startGst builds "<capture> ! <convert/scale> ! <encoder> ! appsink".
func startGst(ctx context.Context, capture string, cfg Config, info SourceInfo) (*gstSource, error) {
	a, err := loadGst()
	if err != nil {
		return nil, err
	}
	enc, err := pickEncoder(a)
	if err != nil {
		return nil, err
	}
	// A single dimension keeps the screen's aspect ratio.
	scale := ""
	if cfg.Width > 0 {
		scale += fmt.Sprintf(",width=%d", cfg.Width)
	}
	if cfg.Height > 0 {
		scale += fmt.Sprintf(",height=%d", cfg.Height)
	}
	convert := "videoconvert ! videoscale"
	caps := "video/x-raw,format=NV12" + scale + ",pixel-aspect-ratio=1/1"
	if strings.HasPrefix(enc.element, "va") && a.has("vapostproc") {
		// Colour conversion and scaling on the GPU.
		convert = "vapostproc"
		caps = "video/x-raw(memory:VAMemory),format=NV12" + scale
	}
	desc := fmt.Sprintf("%s ! %s ! %s ! queue max-size-buffers=2 leaky=downstream ! %s name=enc %s ! "+
		"h264parse config-interval=-1 ! video/x-h264,stream-format=byte-stream,alignment=au ! "+
		"appsink name=sink sync=false max-buffers=8 drop=false",
		capture, convert, caps, enc.element, enc.props(cfg.Kbps, cfg.FPS))
	var gerr unsafe.Pointer
	pipe := a.parseLaunch(desc, &gerr)
	if msg := a.takeError(gerr); msg != "" || pipe == nil {
		if pipe != nil {
			a.objectUnref(pipe)
		}
		return nil, fmt.Errorf("could not build the capture pipeline: %s", msg)
	}
	s := &gstSource{
		api: a, pipe: pipe, encoder: enc, info: info,
		frames: make(chan Frame, 4), stop: make(chan struct{}), done: make(chan struct{}), start: time.Now(),
	}
	s.info.Encoder = enc.element
	s.enc = a.binGetByName(pipe, "enc")
	s.sink = a.binGetByName(pipe, "sink")
	s.bus = a.getBus(pipe)
	if a.setState(pipe, gstStatePlaying) == 0 { // GST_STATE_CHANGE_FAILURE
		s.release()
		return nil, errors.New("the capture pipeline did not start")
	}
	go s.loop(ctx)
	return s, nil
}

func (s *gstSource) loop(ctx context.Context) {
	defer close(s.done)
	defer close(s.frames)
	a := s.api
	for {
		select {
		case <-s.stop:
			return
		case <-ctx.Done():
			return
		default:
		}
		if msg := a.busPop(s.bus, 0, gstMsgError|gstMsgEOS); msg != nil {
			var gerr, debug unsafe.Pointer
			text := "screen capture ended"
			// GstMessage.type follows the 64-byte GstMiniObject header.
			if *(*int32)(unsafe.Add(msg, 64)) == gstMsgError {
				a.parseError(msg, &gerr, &debug)
				if m := a.takeError(gerr); m != "" {
					text = m
				}
				if debug != nil {
					a.free(debug)
				}
			}
			a.miniObjectUnref(msg)
			s.setErr(errors.New(text))
			return
		}
		sample := a.appSinkTryPullSample(s.sink, uint64(100*time.Millisecond))
		if sample == nil {
			continue
		}
		buf := a.sampleGetBuffer(sample)
		n := a.bufferGetSize(buf)
		data := make([]byte, n)
		if n > 0 {
			a.bufferExtract(buf, 0, unsafe.Pointer(&data[0]), n)
		}
		a.miniObjectUnref(sample)
		f := Frame{Key: isKeyframe(data), PTS: time.Since(s.start).Microseconds(), Data: data}
		select {
		case s.frames <- f:
		case <-s.stop:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (s *gstSource) setErr(err error) {
	s.mu.Lock()
	if s.err == nil && !s.closed {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *gstSource) Info() SourceInfo     { return s.info }
func (s *gstSource) Frames() <-chan Frame { return s.frames }
func (s *gstSource) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *gstSource) RequestKeyframe() {
	if ev := s.api.forceKeyUnit(gstClockNone, true, 0); ev != nil {
		s.api.sendEvent(s.sink, ev) // travels upstream to the encoder
	}
}

func (s *gstSource) SetBitrate(kbps int) {
	if s.enc == nil {
		return
	}
	var v [24]byte // GValue
	p := unsafe.Pointer(&v[0])
	s.api.valueInit(p, gTypeUint)
	s.api.valueSetUint(p, uint32(kbps)*s.encoder.bitScale)
	s.api.setProperty(s.enc, "bitrate", p)
	s.api.valueUnset(p)
}

func (s *gstSource) Inject(e Event) error {
	if s.inject == nil {
		return ErrInputUnsupported
	}
	return s.inject(e)
}

func (s *gstSource) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop)
	<-s.done
	s.release()
	if s.onClose != nil {
		s.onClose()
	}
	return nil
}

func (s *gstSource) release() {
	a := s.api
	a.setState(s.pipe, gstStateNull)
	for _, o := range []unsafe.Pointer{s.enc, s.sink, s.bus, s.pipe} {
		if o != nil {
			a.objectUnref(o)
		}
	}
}

// isKeyframe reports whether an Annex-B access unit contains an IDR slice.
func isKeyframe(au []byte) bool {
	for i := 0; ; {
		j := bytes.Index(au[i:], []byte{0, 0, 1})
		if j < 0 || i+j+3 >= len(au) {
			return false
		}
		i += j + 3
		if au[i]&0x1f == 5 {
			return true
		}
	}
}

// dlopen loads an already-installed shared library (cached by the loader).
func dlopen(name string) (uintptr, error) {
	return purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
}

// register binds fn to symbol name, failing instead of panicking when the
// installed GStreamer lacks it.
func register(fn any, lib uintptr, name string) error {
	if _, err := purego.Dlsym(lib, name); err != nil {
		return fmt.Errorf("GStreamer symbol %s is missing", name)
	}
	purego.RegisterLibFunc(fn, lib, name)
	return nil
}
