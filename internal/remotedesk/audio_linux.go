//go:build linux && !android

package remotedesk

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
	"unsafe"
)

// Desktop sound: the monitor of the default output (what the speakers
// play) through PipeWire's Pulse server, encoded as Opus at 48 kHz stereo
// in 20 ms frames. Silence suppression (DTX) makes a quiet desktop send
// almost nothing. DEVICEBRIDGE_AUDIO_DEVICE picks another source.

type gstAudio struct {
	api     *gstAPI
	pipe    unsafe.Pointer
	sink    unsafe.Pointer
	bus     unsafe.Pointer
	packets chan AudioPacket
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
}

func startGstAudio(kbps int) (*gstAudio, error) {
	a, err := loadGst()
	if err != nil {
		return nil, err
	}
	for _, e := range []string{"pulsesrc", "opusenc", "audioconvert", "audioresample"} {
		if !a.has(e) {
			return nil, fmt.Errorf("GStreamer element %s is missing", e)
		}
	}
	device := os.Getenv("DEVICEBRIDGE_AUDIO_DEVICE")
	if device == "" {
		device = "@DEFAULT_MONITOR@"
	}
	desc := fmt.Sprintf("pulsesrc device=%q buffer-time=40000 latency-time=10000 do-timestamp=true ! "+
		"audioconvert ! audioresample ! audio/x-raw,rate=48000,channels=2 ! "+
		"opusenc bitrate=%d frame-size=20 dtx=true bitrate-type=constrained-vbr audio-type=generic ! "+
		"appsink name=sink sync=false max-buffers=50 drop=true", device, kbps*1000)
	var gerr unsafe.Pointer
	pipe := a.parseLaunch(desc, &gerr)
	if msg := a.takeError(gerr); msg != "" || pipe == nil {
		if pipe != nil {
			a.objectUnref(pipe)
		}
		return nil, fmt.Errorf("audio pipeline: %s", msg)
	}
	g := &gstAudio{api: a, pipe: pipe, packets: make(chan AudioPacket, 16),
		stop: make(chan struct{}), done: make(chan struct{})}
	g.sink = a.binGetByName(pipe, "sink")
	g.bus = a.getBus(pipe)
	if a.setState(pipe, gstStatePlaying) == 0 {
		g.release()
		return nil, errors.New("the audio capture did not start")
	}
	go g.loop()
	return g, nil
}

func (g *gstAudio) loop() {
	defer close(g.done)
	defer close(g.packets)
	a := g.api
	start := time.Now()
	for {
		select {
		case <-g.stop:
			return
		default:
		}
		if msg := a.busPop(g.bus, 0, gstMsgError|gstMsgEOS); msg != nil {
			a.miniObjectUnref(msg)
			return // sound stops; the picture continues
		}
		sample := a.appSinkTryPullSample(g.sink, uint64(100*time.Millisecond))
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
		// DTX emits tiny comfort-noise frames during silence; the
		// decoder conceals the gap without them.
		if len(data) <= 3 {
			continue
		}
		select {
		case g.packets <- AudioPacket{PTS: time.Since(start).Microseconds(), Data: data}:
		default: // the session is behind: drop rather than add latency
		}
	}
}

func (g *gstAudio) Close() {
	g.once.Do(func() {
		close(g.stop)
		<-g.done
		g.release()
	})
}

func (g *gstAudio) release() {
	a := g.api
	a.setState(g.pipe, gstStateNull)
	for _, o := range []unsafe.Pointer{g.sink, g.bus, g.pipe} {
		if o != nil {
			a.objectUnref(o)
		}
	}
}
