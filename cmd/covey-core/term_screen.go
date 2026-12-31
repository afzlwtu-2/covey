//go:build !slim || agents || mcp

// The full-screen terminal machinery `covey agents` and its chat screen share: raw mode with the alternate screen, mouse, touch and paste reports, reading keys, taps, wheel turns and pastes, painting styled lines that fit, the menu lines, and the window-size and hang-up signals.
package main

import (
	"bufio"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// screenIO is the terminal a screen draws on; tests pass a fake one.
type screenIO struct {
	enter func() error // raw mode, alternate screen, mouse reports
	leave func()       // back to the normal screen and line mode
	size  func() (int, int)
}

// realScreen is in and out when both are a terminal that can draw a full screen.
func realScreen(in io.Reader, out io.Writer) (screenIO, bool) {
	fi, ok1 := in.(*os.File)
	fo, ok2 := out.(*os.File)
	if !ok1 || !ok2 || !term.IsTerminal(int(fi.Fd())) || !term.IsTerminal(int(fo.Fd())) || os.Getenv("TERM") == "dumb" {
		return screenIO{}, false
	}
	fd := int(fi.Fd())
	var old *term.State
	return screenIO{
		enter: func() error {
			st, err := term.MakeRaw(fd)
			if err != nil {
				return err
			}
			old = st
			// Alternate screen, no cursor, no line wrap, mouse and touch reports (SGR), and
			// pastes marked as such (so a pasted line break does not send a message).
			_, err = io.WriteString(fo, "\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[?1000h\x1b[?1006h\x1b[?2004h")
			return err
		},
		leave: func() {
			_, _ = io.WriteString(fo, "\x1b[?2004l\x1b[?1006l\x1b[?1000l\x1b[?7h\x1b[?25h\x1b[?1049l")
			if old != nil {
				_ = term.Restore(fd, old)
				old = nil
			}
		},
		size: func() (int, int) {
			if w, h, err := term.GetSize(int(fo.Fd())); err == nil && w > 0 && h > 0 {
				return w, h
			}
			return 40, 24
		},
	}, true
}

// paintScreen writes the lines from the top left on a screen width cells wide, clearing the
// rest of each line and everything below; cursor, when set, is where the terminal's cursor
// shows (1-based column and row), else it stays hidden.
func paintScreen(out io.Writer, lines []string, width int, cursor *[2]int) {
	var b strings.Builder
	b.WriteString("\x1b[?25l\x1b[H")
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(line)
		// A line that reaches the last column keeps it: erasing there would erase its sign.
		if textWidth(stripANSI(line)) < width {
			b.WriteString("\x1b[K")
		}
	}
	b.WriteString("\x1b[J")
	if cursor != nil {
		b.WriteString("\x1b[" + strconv.Itoa(cursor[1]) + ";" + strconv.Itoa(cursor[0]) + "H\x1b[?25h")
	}
	_, _ = io.WriteString(out, b.String())
}

// screenSignals calls redraw when the window changes size and leave (then exits) when the
// terminal hangs up or the process is asked to end, until stop closes.
func screenSignals(stop <-chan struct{}, redraw, leave func()) {
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		defer signal.Stop(resize)
		defer signal.Stop(ended)
		for {
			select {
			case <-stop:
				return
			case <-resize:
				redraw()
			case <-ended:
				leave()
				os.Exit(0)
			}
		}
	}()
}

// readKey reads one key from a terminal in raw mode. An escape sequence arrives in one
// write, so a lone Esc is an Esc byte with nothing buffered after it.
func readKey(in *bufio.Reader) (tkey, error) {
	r, _, err := in.ReadRune()
	if err != nil {
		return tkey{}, err
	}
	switch r {
	case '\r':
		return tkey{name: "enter"}, nil
	case '\n':
		return tkey{name: "newline"}, nil // Ctrl-J; Enter sends \r in raw mode
	case '\t':
		return tkey{name: "tab"}, nil
	case 0x7f, 0x08:
		return tkey{name: "bs"}, nil
	case 0x01:
		return tkey{name: "ctrl-a"}, nil
	case 0x03:
		return tkey{name: "ctrl-c"}, nil
	case 0x04:
		return tkey{name: "ctrl-d"}, nil
	case 0x05:
		return tkey{name: "ctrl-e"}, nil
	case 0x0b:
		return tkey{name: "ctrl-k"}, nil
	case 0x0e:
		return tkey{name: "down"}, nil // Ctrl-N
	case 0x0f:
		return tkey{name: "ctrl-o"}, nil
	case 0x10:
		return tkey{name: "up"}, nil // Ctrl-P
	case 0x12:
		return tkey{name: "ctrl-r"}, nil
	case 0x0c:
		return tkey{name: "ctrl-l"}, nil
	case 0x15:
		return tkey{name: "ctrl-u"}, nil
	case 0x17:
		return tkey{name: "ctrl-w"}, nil
	case 0x1b:
		if in.Buffered() == 0 {
			return tkey{name: "esc"}, nil
		}
		return readEscape(in)
	}
	if r < 0x20 {
		return tkey{}, nil
	}
	return tkey{name: "rune", r: r}, nil
}

func readEscape(in *bufio.Reader) (tkey, error) {
	b, err := in.ReadByte()
	if err != nil {
		return tkey{}, err
	}
	switch b {
	case 'O': // SS3: arrows and Home/End in application mode
		c, err := in.ReadByte()
		if err != nil {
			return tkey{}, err
		}
		return tkey{name: map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'H': "home", 'F': "end"}[c]}, nil
	case '[':
	case '\r', '\n':
		return tkey{name: "alt-enter"}, nil // Alt+Enter (and Shift+Enter in some terminals)
	default:
		if b < 0x20 || b == 0x7f { // Esc, then another Esc or a control key in the same read
			_ = in.UnreadByte()
			return tkey{name: "esc"}, nil
		}
		return tkey{}, nil // Alt with a key
	}
	var params []byte
	for {
		c, err := in.ReadByte()
		if err != nil {
			return tkey{}, err
		}
		if c >= 0x40 && c <= 0x7e && !(c == '<' && len(params) == 0) {
			k := csiKey(string(params), c)
			if k.name == "paste-start" {
				return readPaste(in)
			}
			return k, nil
		}
		params = append(params, c)
		if len(params) > 32 {
			return tkey{}, nil
		}
	}
}

// readPaste reads a bracketed paste up to its end mark (or 1 MB) as one key.
func readPaste(in *bufio.Reader) (tkey, error) {
	const end = "\x1b[201~"
	var b strings.Builder
	for b.Len() < 1<<20 {
		r, _, err := in.ReadRune()
		if err != nil {
			return tkey{name: "paste", text: b.String()}, nil
		}
		b.WriteRune(r)
		if r == '~' && strings.HasSuffix(b.String(), end) {
			s := b.String()
			return tkey{name: "paste", text: s[:len(s)-len(end)]}, nil
		}
	}
	return tkey{name: "paste", text: b.String()}, nil
}

func csiKey(params string, final byte) tkey {
	if rest, ok := strings.CutPrefix(params, "<"); ok {
		// SGR mouse: button;x;y, M pressed and m released.
		f := strings.Split(rest, ";")
		if len(f) != 3 || final != 'M' {
			return tkey{}
		}
		b, _ := strconv.Atoi(f[0])
		x, _ := strconv.Atoi(f[1])
		y, _ := strconv.Atoi(f[2])
		switch {
		case b&64 != 0 && b&1 == 0:
			return tkey{name: "wheelup", x: x, y: y}
		case b&64 != 0:
			return tkey{name: "wheeldown", x: x, y: y}
		case b&32 != 0 || b&3 != 0:
			return tkey{} // a drag or another button
		}
		return tkey{name: "click", x: x, y: y}
	}
	switch final {
	case 'A':
		return tkey{name: "up"}
	case 'B':
		return tkey{name: "down"}
	case 'C':
		return tkey{name: "right"}
	case 'D':
		return tkey{name: "left"}
	case 'H':
		return tkey{name: "home"}
	case 'F':
		return tkey{name: "end"}
	case 'Z':
		return tkey{name: "tab"} // Shift-Tab
	case 'u': // CSI 13;2u: Shift+Enter where the terminal reports modified keys
		if strings.HasPrefix(params, "13;") {
			return tkey{name: "alt-enter"}
		}
	case '~':
		n, rest, _ := strings.Cut(params, ";")
		if n == "27" && strings.HasSuffix(rest, ";13") { // xterm's modifyOtherKeys Shift+Enter
			return tkey{name: "alt-enter"}
		}
		if n == "200" {
			return tkey{name: "paste-start"}
		}
		return tkey{name: map[string]string{"1": "home", "7": "home", "4": "end", "8": "end", "5": "pgup", "6": "pgdn", "3": "del"}[n]}
	}
	return tkey{}
}

// ---- styled lines ----

// seg is a run of text with one SGR style ("" plain, "1" bold, "2" dim…).
type seg struct{ text, style string }

func segWidth(ss []seg) int {
	n := 0
	for _, s := range ss {
		n += textWidth(s.text)
	}
	return n
}

// painter styles text for a terminal with or without colors.
type painter struct{ color bool }

// paint joins the segments, padded to w cells; inverted marks the selection (with › in
// front where there are no colors).
func (p painter) paint(ss []seg, w int, inverted bool) string {
	if inverted && !p.color {
		ss = append([]seg{{"›", ""}}, ss...)
		if t := ss[1].text; strings.HasPrefix(t, " ") {
			ss[1].text = t[1:]
		}
	}
	var b strings.Builder
	used := 0
	for _, s := range ss {
		t := fitWidth(s.text, w-used)
		if t == "" {
			continue
		}
		used += textWidth(t)
		b.WriteString(p.sgr(s.style, inverted, t))
	}
	if inverted && used < w {
		b.WriteString(p.sgr("", true, strings.Repeat(" ", w-used)))
	}
	return b.String()
}

func (p painter) sgr(style string, inverted bool, t string) string {
	codes, href, hasLink := strings.Cut(style, "\x00")
	if !p.color {
		return t
	}
	if inverted {
		codes = strings.Trim(codes+";7", ";")
	}
	out := t
	if codes != "" {
		out = "\x1b[" + codes + "m" + out + "\x1b[0m"
	}
	if hasLink && isSafeLink(href) {
		out = "\x1b]8;;" + href + "\x1b\\" + out + "\x1b]8;;\x1b\\"
	}
	return out
}

// line is left text and a right-aligned note; the note goes first when there is no room.
func (p painter) line(w int, left []seg, right, rstyle string, inverted bool) string {
	rw := textWidth(right)
	if right == "" || segWidth(left)+rw+2 > w && w-rw-2 < 12 {
		return p.paint(left, w, inverted)
	}
	lw := w - rw - 1
	clipped := clipSegs(left, lw)
	pad := lw - segWidth(clipped)
	ss := append(clipped, seg{strings.Repeat(" ", pad+1), ""}, seg{right, rstyle})
	return p.paint(ss, w, inverted)
}

// menuLine is line j of a menu drawn over a list: its title, then one item per line with its
// note on the right.
func (p painter) menuLine(m *listMenu, w, j int) string {
	if j == 0 {
		if m.searchable {
			lead := m.title + ": "
			if len(m.query) == 0 {
				ph := firstNonEmptyString(m.placeholder, "type to search")
				return p.paint([]seg{{lead, "1"}, {ph, "2"}}, w, false)
			}
			q := string(m.query)
			room := max(w-textWidth(lead)-1, 4)
			if textWidth(q) > room {
				q = "…" + tailWidth(q, room-1)
			}
			return p.paint([]seg{{lead, "1"}, {q, "1;36"}, {"▏", "2"}}, w, false)
		}
		return p.paint([]seg{{m.title, "1"}}, w, false)
	}
	i := j - 1
	if i >= len(m.items) {
		return ""
	}
	it := m.items[i]
	lead := "  "
	if !m.searchable && i < 9 && !it.disabled {
		lead = strconv.Itoa(i+1) + " "
	}
	style := ""
	if it.disabled {
		style = "2"
	}
	label := it.label
	right := it.right
	if room := w - textWidth(lead) - textWidth(label) - 2; right != "" && textWidth(right) > room {
		right = fitWidth(right, max(room, 0))
		if room < 8 {
			right = ""
		}
	}
	return p.line(w, []seg{{lead, "2"}, {label, style}}, right, "2", i == m.sel)
}

func padTo(s string, w int) string {
	if n := textWidth(stripANSI(s)); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// clipSegs cuts the segments to w cells with an ellipsis.
func clipSegs(ss []seg, w int) []seg {
	if segWidth(ss) <= w {
		return ss
	}
	var out []seg
	used := 0
	for _, s := range ss {
		tw := textWidth(s.text)
		if used+tw <= w-1 {
			out = append(out, s)
			used += tw
			continue
		}
		out = append(out, seg{fitWidth(s.text, w-used), s.style})
		break
	}
	return out
}
