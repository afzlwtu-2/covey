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

// The Covey mark (a flock rising across a sun) in the 68-unit box the app
// draws it in (x 20..88, y 18..86): a ring and three birds.
const (
	markLeft, markTop, markSpan = 20.0, 18.0, 68.0
	sunX, sunY, sunR, ringWidth = 60.0, 48.0, 24.0, 5.0
	birdPath                    = "M-1 -0.22C-0.66 -0.8 -0.24 -0.78 0 -0.18C0.24 -0.78 0.66 -0.8 1 -0.22C0.58 -0.4 0.24 -0.2 0 0.42C-0.24 -0.2 -0.58 -0.4 -1 -0.22Z"
	badgeX, badgeY, badgeR      = 79.0, 27.0, 9.0
)

var birds = []struct{ x, y, s float64 }{{63, 45, 17}, {45, 62, 12}, {32, 74, 8.5}}

func symbolicSVG(attention bool) []byte {
	var b bytes.Buffer
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="20 18 68 68">
<style id="current-color-scheme" type="text/css">.ColorScheme-Text{color:#dedede}.ColorScheme-NegativeText{color:#da4453}</style>
<g class="ColorScheme-Text" fill="currentColor" style="fill:currentColor">
<path fill-rule="evenodd" d="M33.5 48a26.5 26.5 0 1 0 53 0a26.5 26.5 0 1 0 -53 0ZM38.5 48a21.5 21.5 0 1 0 43 0a21.5 21.5 0 1 0 -43 0Z"/>
`)
	for _, bird := range birds {
		b.WriteString(`<path transform="translate(` + ftoa(bird.x) + ` ` + ftoa(bird.y) + `) rotate(-12) scale(` + ftoa(bird.s) + `)" d="` + birdPath + `"/>` + "\n")
	}
	b.WriteString("</g>\n")
	if attention {
		b.WriteString(`<circle class="ColorScheme-NegativeText error" cx="79" cy="27" r="9" fill="currentColor" style="fill:currentColor"/>` + "\n")
	}
	b.WriteString("</svg>\n")
	return b.Bytes()
}

func ftoa(f float64) string {
	s := []byte{}
	if f == math.Trunc(f) {
		return string(appendInt(s, int(f)))
	}
	s = appendInt(s, int(f))
	return string(append(append(s, '.'), byte('0'+int(math.Round((f-math.Trunc(f))*10)))))
}

func appendInt(b []byte, n int) []byte {
	if n == 0 {
		return append(b, '0')
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return append(b, d...)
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

// birdPolygon flattens the bird path (unit coordinates).
var birdPolygon = func() [][2]float64 {
	segs := [][4][2]float64{
		{{-1, -0.22}, {-0.66, -0.8}, {-0.24, -0.78}, {0, -0.18}},
		{{0, -0.18}, {0.24, -0.78}, {0.66, -0.8}, {1, -0.22}},
		{{1, -0.22}, {0.58, -0.4}, {0.24, -0.2}, {0, 0.42}},
		{{0, 0.42}, {-0.24, -0.2}, {-0.58, -0.4}, {-1, -0.22}},
	}
	var poly [][2]float64
	for _, c := range segs {
		for i := 0; i < 16; i++ {
			t := float64(i) / 16
			u := 1 - t
			poly = append(poly, [2]float64{
				u*u*u*c[0][0] + 3*u*u*t*c[1][0] + 3*u*t*t*c[2][0] + t*t*t*c[3][0],
				u*u*u*c[0][1] + 3*u*u*t*c[1][1] + 3*u*t*t*c[2][1] + t*t*t*c[3][1],
			})
		}
	}
	return poly
}()

func inPolygon(x, y float64, poly [][2]float64) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a[1] > y) != (b[1] > y) && x < (b[0]-a[0])*(y-a[1])/(b[1]-a[1])+a[0] {
			in = !in
		}
	}
	return in
}

// inMark reports whether a point of the 68-unit box is on the mark.
func inMark(u, v float64) bool {
	if d := math.Hypot(u-sunX, v-sunY); math.Abs(d-sunR) <= ringWidth/2 {
		return true
	}
	rot := 12 * math.Pi / 180
	for _, bird := range birds {
		dx, dy := u-bird.x, v-bird.y
		x := (dx*math.Cos(rot) - dy*math.Sin(rot)) / bird.s
		y := (dx*math.Sin(rot) + dy*math.Cos(rot)) / bird.s
		if inPolygon(x, y, birdPolygon) {
			return true
		}
	}
	return false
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
