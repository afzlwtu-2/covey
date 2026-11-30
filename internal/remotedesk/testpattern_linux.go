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
	w, h := 1280, 720
	switch {
	case cfg.Width > 0 && cfg.Height > 0:
		w, h = cfg.Width, cfg.Height
	case cfg.Height > 0:
		w, h = cfg.Height*16/9&^1, cfg.Height
	case cfg.Width > 0:
		w, h = cfg.Width, cfg.Width*9/16&^1
	}
	capture := fmt.Sprintf("videotestsrc is-live=true pattern=ball ! video/x-raw,width=%d,height=%d,framerate=%d/1", w, h, cfg.FPS)
	// Nominal inputs let tests exercise control; injection is a no-op.
	return startGst(ctx, capture, cfg, SourceInfo{Width: w, Height: h, Inputs: []string{"pointer", "keyboard"}})
}
