//go:build linux && !android

package remotedesk

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// AudioPlayer plays a host's Opus stream on this desktop (Pulse/PipeWire)
// with a short buffer; lost or late packets are concealed by the decoder.
type AudioPlayer struct {
	api     *gstAPI
	memdup  func(data unsafe.Pointer, size uint64) unsafe.Pointer
	push    func(src, buf unsafe.Pointer) int32
	pipe    unsafe.Pointer
	src     unsafe.Pointer
	mu      sync.Mutex
	closed  bool
	lastPTS int64
}

// NewAudioPlayer starts playback on the default output.
func NewAudioPlayer() (*AudioPlayer, error) {
	a, err := loadGst()
	if err != nil {
		return nil, err
	}
	for _, e := range []string{"appsrc", "opusdec", "audioconvert", "audioresample"} {
		if !a.has(e) {
			return nil, fmt.Errorf("GStreamer element %s is missing", e)
		}
	}
	core, err := dlopen("libgstreamer-1.0.so.0")
	if err != nil {
		return nil, err
	}
	app, err := dlopen("libgstapp-1.0.so.0")
	if err != nil {
		return nil, err
	}
	p := &AudioPlayer{api: a}
	if err := register(&p.memdup, core, "gst_buffer_new_memdup"); err != nil {
		return nil, err
	}
	if err := register(&p.push, app, "gst_app_src_push_buffer"); err != nil {
		return nil, err
	}
	sink := "autoaudiosink sync=false"
	if a.has("pulsesink") {
		sink = "pulsesink sync=false buffer-time=60000 latency-time=10000"
	}
	desc := "appsrc name=src is-live=true format=time do-timestamp=true max-bytes=16384 " +
		"caps=\"audio/x-opus,channel-mapping-family=0,channels=2,rate=48000\" ! " +
		"opusdec plc=true ! audioconvert ! audioresample ! " + sink
	var gerr unsafe.Pointer
	pipe := a.parseLaunch(desc, &gerr)
	if msg := a.takeError(gerr); msg != "" || pipe == nil {
		if pipe != nil {
			a.objectUnref(pipe)
		}
		return nil, fmt.Errorf("audio player: %s", msg)
	}
	p.pipe = pipe
	p.src = a.binGetByName(pipe, "src")
	if a.setState(pipe, gstStatePlaying) == 0 {
		p.Close()
		return nil, errors.New("audio playback did not start")
	}
	return p, nil
}

// Push queues one Opus packet for playback.
func (p *AudioPlayer) Push(pkt AudioPacket) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(pkt.Data) == 0 {
		return
	}
	buf := p.memdup(unsafe.Pointer(&pkt.Data[0]), uint64(len(pkt.Data)))
	if buf != nil {
		p.push(p.src, buf) // takes the buffer
	}
	p.lastPTS = pkt.PTS
}

func (p *AudioPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	a := p.api
	a.setState(p.pipe, gstStateNull)
	if p.src != nil {
		a.objectUnref(p.src)
	}
	a.objectUnref(p.pipe)
}
