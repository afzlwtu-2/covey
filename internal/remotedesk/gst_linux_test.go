//go:build linux && !android

package remotedesk

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGstTestPatternEncodesKeyframeFirst(t *testing.T) {
	b, err := Pick("test-pattern-v1")
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	src, err := b.Open(ctx, Sanitize(Config{Width: 640, Height: 360, FPS: 30, Kbps: 2000}, false))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.SetBitrate(1500)
	var frames, keys int
	for frames < 20 {
		select {
		case f, ok := <-src.Frames():
			if !ok {
				t.Fatalf("capture ended: %v", src.Err())
			}
			if frames == 0 && !f.Key {
				t.Fatal("first frame is not a keyframe")
			}
			if f.Key {
				keys++
			}
			frames++
			if frames == 10 {
				src.RequestKeyframe()
			}
		case <-ctx.Done():
			t.Fatal("no frames")
		}
	}
	if keys < 2 {
		t.Fatalf("forced keyframe not produced: %d keyframes in %d frames (%s)", keys, frames, src.Info().Encoder)
	}
	t.Logf("encoder %s, %d keyframes in %d frames", src.Info().Encoder, keys, frames)
}

func TestShmRendererDecodesToSharedMemory(t *testing.T) {
	b, err := Pick("test-pattern-v1")
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	src, err := b.Open(ctx, Sanitize(Config{Width: 640, Height: 360, FPS: 30, Kbps: 2000}, false))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	path := filepath.Join(t.TempDir(), "frame.shm")
	r, err := NewShmRenderer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	go func() {
		for f := range src.Frames() {
			if r.Push(f.Data) != nil {
				return
			}
		}
	}()
	var got [3]uint32
	for got[0] < 5 {
		select {
		case got = <-r.Frames():
		case <-ctx.Done():
			t.Fatalf("no decoded frames: %v", r.Err())
		}
	}
	if got[1] != 640 || got[2] != 360 {
		t.Fatalf("decoded size %dx%d", got[1], got[2])
	}
	mem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(mem[:4]) != "DBRD" || binary.LittleEndian.Uint32(mem[8:]) != 640 || len(mem) != shmHeader+2*640*360*4 {
		t.Fatalf("bad header %q len=%d", mem[:4], len(mem))
	}
	front := binary.LittleEndian.Uint32(mem[16:])
	frame := mem[shmHeader+int(front)*640*360*4:][:640*360*4]
	lit := 0
	for i := 0; i < len(frame); i += 4 {
		if frame[i] > 200 && frame[i+1] > 200 && frame[i+2] > 200 {
			lit++
		}
	}
	if lit == 0 || frame[3] != 255 {
		t.Fatalf("frame has no ball pixels (lit=%d alpha=%d)", lit, frame[3])
	}
}
