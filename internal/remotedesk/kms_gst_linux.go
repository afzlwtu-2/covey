//go:build linux && !android

package remotedesk

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// dma-buf input for GStreamer: KMS framebuffers are wrapped as DMABuf
// memory and pushed into an appsrc, then imported by GL (Mesa reads every
// modifier the compositor scans out, including compressed ones).

type gstDmabufAPI struct {
	allocatorNew     func() unsafe.Pointer
	allocatorAlloc   func(alloc unsafe.Pointer, fd int32, size uint64) unsafe.Pointer
	bufferNew        func() unsafe.Pointer
	bufferAppend     func(buf, mem unsafe.Pointer)
	addVideoMetaFull func(buf unsafe.Pointer, flags, format int32, w, h, nPlanes uint32, offset, stride unsafe.Pointer) unsafe.Pointer
	formatFromString func(s string) int32
	pushBuffer       func(src, buf unsafe.Pointer) int32
	endOfStream      func(src unsafe.Pointer) int32

	alloc     unsafe.Pointer
	formatDRM int32
}

var (
	dmabufOnce sync.Once
	dmabufAPI  *gstDmabufAPI
	dmabufErr  error
)

func loadGstDmabuf() (*gstDmabufAPI, error) {
	dmabufOnce.Do(func() {
		if _, err := loadGst(); err != nil {
			dmabufErr = err
			return
		}
		libs := map[string]uintptr{}
		for _, n := range []string{"libgstreamer-1.0.so.0", "libgstallocators-1.0.so.0", "libgstvideo-1.0.so.0", "libgstapp-1.0.so.0"} {
			h, err := dlopen(n)
			if err != nil {
				dmabufErr = fmt.Errorf("GStreamer library %s is missing", n)
				return
			}
			libs[n] = h
		}
		a := &gstDmabufAPI{}
		for _, r := range []struct {
			fn   any
			lib  string
			name string
		}{
			{&a.allocatorNew, "libgstallocators-1.0.so.0", "gst_dmabuf_allocator_new"},
			{&a.allocatorAlloc, "libgstallocators-1.0.so.0", "gst_dmabuf_allocator_alloc"},
			{&a.bufferNew, "libgstreamer-1.0.so.0", "gst_buffer_new"},
			{&a.bufferAppend, "libgstreamer-1.0.so.0", "gst_buffer_append_memory"},
			{&a.addVideoMetaFull, "libgstvideo-1.0.so.0", "gst_buffer_add_video_meta_full"},
			{&a.formatFromString, "libgstvideo-1.0.so.0", "gst_video_format_from_string"},
			{&a.pushBuffer, "libgstapp-1.0.so.0", "gst_app_src_push_buffer"},
			{&a.endOfStream, "libgstapp-1.0.so.0", "gst_app_src_end_of_stream"},
		} {
			if err := register(r.fn, libs[r.lib], r.name); err != nil {
				dmabufErr = err
				return
			}
		}
		a.formatDRM = a.formatFromString("DMA_DRM")
		if a.formatDRM == 0 { // GST_VIDEO_FORMAT_UNKNOWN
			dmabufErr = errors.New("GStreamer is too old for DMA_DRM video (1.24 or newer is needed)")
			return
		}
		a.alloc = a.allocatorNew()
		dmabufAPI = a
	})
	return dmabufAPI, dmabufErr
}

// dmabufCaps is the appsrc caps string for frames like f. Frames arrive
// only on screen changes; fps is the nominal rate for rate control.
func dmabufCaps(f kmsFrame, fps int) string {
	return fmt.Sprintf("video/x-raw(memory:DMABuf),format=DMA_DRM,drm-format=%s:0x%016x,width=%d,height=%d,framerate=%d/1",
		fourccString(f.Fourcc), f.Modifier, f.Width, f.Height, max(fps, 0))
}

// pushDmabuf wraps f's descriptors in a buffer and hands it to appsrc. It
// takes ownership of f.FDs whether or not the push succeeds.
func (a *gstDmabufAPI) pushDmabuf(src unsafe.Pointer, f kmsFrame) error {
	buf := a.bufferNew()
	if buf == nil {
		closeFDs(f.FDs)
		return errors.New("could not allocate a frame buffer")
	}
	// One memory per distinct descriptor; planes address them by offset
	// within the concatenated buffer.
	var base []uint64
	var total uint64
	for _, fd := range f.FDs {
		size, err := unix.Seek(fd, 0, unix.SEEK_END)
		if err != nil || size <= 0 {
			size = int64(f.Pitches[0]) * int64(f.Height)
		}
		mem := a.allocatorAlloc(a.alloc, int32(fd), uint64(size))
		if mem == nil {
			_ = unix.Close(fd)
			continue
		}
		a.bufferAppend(buf, mem)
		base = append(base, total)
		total += uint64(size)
	}
	var offsets [4]uint64
	var strides [4]int32
	for i := range f.Offsets {
		if i >= 4 || f.FDIndex[i] >= len(base) {
			break
		}
		offsets[i] = base[f.FDIndex[i]] + uint64(f.Offsets[i])
		strides[i] = int32(f.Pitches[i])
	}
	a.addVideoMetaFull(buf, 0, a.formatDRM, f.Width, f.Height, uint32(len(f.Offsets)),
		unsafe.Pointer(&offsets[0]), unsafe.Pointer(&strides[0]))
	if r := a.pushBuffer(src, buf); r != 0 { // GST_FLOW_OK
		return fmt.Errorf("frame push failed (%d)", r)
	}
	return nil
}

// kmsImportCheck pushes one exported frame through GL import and returns
// the mean and spread of the downscaled luma-ish values, proving that the
// framebuffer was read (a failed import gives an error or a flat image).
func kmsImportCheck(c *kmsCard, convert string) (mean, spread float64, err error) {
	a, err := loadGst()
	if err != nil {
		return 0, 0, err
	}
	d, err := loadGstDmabuf()
	if err != nil {
		return 0, 0, err
	}
	s, err := c.scanout(0)
	if err != nil {
		return 0, 0, err
	}
	f, err := c.export(s.FbID)
	if err != nil {
		return 0, 0, err
	}
	desc := fmt.Sprintf("appsrc name=src is-live=true format=time do-timestamp=true caps=\"%s\" ! %s ! "+
		"video/x-raw,format=RGBA,width=96,height=54 ! appsink name=sink sync=false", dmabufCaps(f, 0), convert)
	var gerr unsafe.Pointer
	pipe := a.parseLaunch(desc, &gerr)
	if msg := a.takeError(gerr); msg != "" || pipe == nil {
		closeFDs(f.FDs)
		return 0, 0, fmt.Errorf("pipeline: %s", msg)
	}
	defer a.objectUnref(pipe)
	src := a.binGetByName(pipe, "src")
	sink := a.binGetByName(pipe, "sink")
	bus := a.getBus(pipe)
	defer func() {
		a.setState(pipe, gstStateNull)
		a.objectUnref(src)
		a.objectUnref(sink)
		a.objectUnref(bus)
	}()
	a.setState(pipe, gstStatePlaying)
	if err := d.pushDmabuf(src, f); err != nil {
		return 0, 0, err
	}
	sample := a.appSinkTryPullSample(sink, uint64(5e9))
	if sample == nil {
		if msg := a.busPop(bus, 0, gstMsgError); msg != nil {
			var ge, dbg unsafe.Pointer
			a.parseError(msg, &ge, &dbg)
			text := a.takeError(ge)
			if dbg != nil {
				text += ": " + cString(dbg)
				a.free(dbg)
			}
			a.miniObjectUnref(msg)
			return 0, 0, errors.New(text)
		}
		return 0, 0, errors.New("no frame came out of the import pipeline")
	}
	defer a.miniObjectUnref(sample)
	buf := a.sampleGetBuffer(sample)
	n := a.bufferGetSize(buf)
	px := make([]byte, n)
	a.bufferExtract(buf, 0, unsafe.Pointer(&px[0]), n)
	var sum, sq float64
	count := 0
	for i := 0; i+3 < len(px); i += 4 {
		v := (float64(px[i]) + float64(px[i+1]) + float64(px[i+2])) / 3
		sum += v
		sq += v * v
		count++
	}
	mean = sum / float64(count)
	spread = sq/float64(count) - mean*mean
	return mean, spread, nil
}
