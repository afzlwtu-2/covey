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
	// Nominal inputs let tests exercise control. Pointer input moves a
	// synthetic cursor reported like a hardware one, so viewers' cursor
	// drawing can be tested without showing a real screen.
	g, err := startGst(ctx, capture, cfg, SourceInfo{Width: w, Height: h, Inputs: []string{"pointer", "keyboard"}, LocalCursor: true})
	if err != nil {
		return nil, err
	}
	t := &testCursorSource{gstSource: g, w: w, h: h, updates: make(chan Cursor, 8)}
	g.inject = t.inject
	t.updates <- Cursor{Visible: true, X: int32(w / 2), Y: int32(h / 2), ScreenW: w, ScreenH: h, Serial: 1, PNG: testCursorPNG()}
	return t, nil
}

type testCursorSource struct {
	*gstSource
	w, h    int
	updates chan Cursor
}

func (t *testCursorSource) CursorUpdates() <-chan Cursor { return t.updates }

func (t *testCursorSource) inject(e Event) error {
	if e.Kind != InPointerMove && e.Kind != InPointerButton && e.Kind != InTouch {
		return nil
	}
	c := Cursor{Visible: true, X: int32(int(e.X) * (t.w - 1) / 65535), Y: int32(int(e.Y) * (t.h - 1) / 65535),
		ScreenW: t.w, ScreenH: t.h, Serial: 1}
	select {
	case t.updates <- c:
	default:
	}
	return nil
}

// testCursorPNG draws a 24×24 white arrow with a dark outline.
func testCursorPNG() []byte {
	const n = 24
	rgba := make([]byte, n*n*4)
	for y := 0; y < n; y++ {
		for x := 0; x <= y*2/3 && x < n; x++ {
			o := (y*n + x) * 4
			edge := x == 0 || x == y*2/3 || y == n-1
			v := byte(255)
			if edge {
				v = 20
			}
			rgba[o], rgba[o+1], rgba[o+2], rgba[o+3] = v, v, v, 255
		}
	}
	b, _ := encodePNG(n, n, rgba)
	return b
}
