//go:build linux && !android

package remotedesk

import (
	"context"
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
