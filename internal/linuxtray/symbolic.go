package linuxtray

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
)

// Panel icons are monochrome ("symbolic"): the panel paints them in its own
// text color. The tray publishes covey-symbolic by name with IconThemePath
// so COSMIC, KDE Plasma and GNOME recolor it, and a light monochrome pixmap
// of the same shapes for hosts that only take pixmaps.
const (
	SymbolicIcon          = "covey-symbolic"
	SymbolicAttentionIcon = "covey-attention-symbolic"
)

// Use the compact prompt and cursor from the Android status icon.
const (
	markLeft, markTop, markSpan = 31.0, 31.0, 46.0
	strokeRadius                = 2.9
	badgeX, badgeY, badgeR      = 71.0, 37.0, 5.5
)

func symbolicSVG(attention bool) []byte {
	var b bytes.Buffer
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="31 31 46 46">
<style id="current-color-scheme" type="text/css">.ColorScheme-Text{color:#dedede}.ColorScheme-NegativeText{color:#da4453}</style>
<path class="ColorScheme-Text" d="M38 45L48 54L38 63 M56 63H69" fill="none" stroke="currentColor" stroke-width="5.8" stroke-linecap="round" stroke-linejoin="round"/>
`)
	if attention {
		b.WriteString(`<circle class="ColorScheme-NegativeText error" cx="71" cy="37" r="5.5" fill="currentColor" style="fill:currentColor"/>` + "\n")
	}
	b.WriteString("</svg>\n")
	return b.Bytes()
}

// installSymbolicIcons writes the symbolic icons under the user's icon
// folder and returns that folder for IconThemePath ("" when it cannot).
func installSymbolicIcons() string {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		data = filepath.Join(home, ".local", "share")
	}
	root := filepath.Join(data, "icons")
	dir := filepath.Join(root, "hicolor", "scalable", "apps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	for name, body := range map[string][]byte{SymbolicIcon: symbolicSVG(false), SymbolicAttentionIcon: symbolicSVG(true)} {
		path := filepath.Join(dir, name+".svg")
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) {
			continue
		}
		tmp, err := os.CreateTemp(dir, ".covey-")
		if err != nil {
			return ""
		}
		_, err = tmp.Write(body)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(tmp.Name(), 0o644)
		}
		if err == nil {
			err = os.Rename(tmp.Name(), path)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
			return ""
		}
	}
	return root
}

func onStroke(x, y, x1, y1, x2, y2 float64) bool {
	dx, dy := x2-x1, y2-y1
	t := ((x-x1)*dx + (y-y1)*dy) / (dx*dx + dy*dy)
	t = min(1, max(0, t))
	px, py := x-x1-t*dx, y-y1-t*dy
	return px*px+py*py <= strokeRadius*strokeRadius
}

func inMark(u, v float64) bool {
	return onStroke(u, v, 38, 45, 48, 54) ||
		onStroke(u, v, 48, 54, 38, 63) ||
		onStroke(u, v, 56, 63, 69, 63)
}

// symbolicImage rasterizes the mark in a light panel color (4×4 samples per
// pixel), with a red badge for attention.
func symbolicImage(size int, attention bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const n = 4
	for py := range size {
		for px := range size {
			var mark, badge int
			for sy := range n {
				for sx := range n {
					u := markLeft + (float64(px)+(float64(sx)+0.5)/n)/float64(size)*markSpan
					v := markTop + (float64(py)+(float64(sy)+0.5)/n)/float64(size)*markSpan
					if attention && math.Hypot(u-badgeX, v-badgeY) <= badgeR {
						badge++
					} else if inMark(u, v) {
						mark++
					}
				}
			}
			switch {
			case badge > 0:
				img.SetNRGBA(px, py, color.NRGBA{0xDA, 0x44, 0x53, uint8((badge + mark) * 255 / (n * n))})
			case mark > 0:
				img.SetNRGBA(px, py, color.NRGBA{0xDE, 0xDE, 0xDE, uint8(mark * 255 / (n * n))})
			}
		}
	}
	return img
}
