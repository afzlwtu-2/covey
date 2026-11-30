//go:build linux && !android

package remotedesk

import (
	"context"
	"fmt"
)

// The test pattern exercises the full encode and transport path without a
// screen capture permission prompt. It is only used when requested by ID.
func init() {
	Register(BackendSpec{
		ID:       "test-pattern-v1",
		Priority: 0,
		Available: func() error {
			a, err := loadGst()
			if err != nil {
				return err
			}
			_, err = pickEncoder(a)
			return err
		},
		New: func() Backend { return testPattern{} },
	})
}

type testPattern struct{}

func (testPattern) ID() string { return "test-pattern-v1" }

func (testPattern) Open(ctx context.Context, cfg Config) (Source, error) {
	w, h := cfg.Width, cfg.Height
	if w == 0 || h == 0 {
		w, h = 1280, 720
	}
	capture := fmt.Sprintf("videotestsrc is-live=true pattern=ball ! video/x-raw,width=%d,height=%d,framerate=%d/1", w, h, cfg.FPS)
	return startGst(ctx, capture, cfg, SourceInfo{Width: w, Height: h})
}
