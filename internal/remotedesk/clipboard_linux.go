//go:build linux && !android

package remotedesk

import (
	"bufio"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Wayland clipboard through wl-clipboard. COSMIC, wlroots and KDE offer the
// ext/wlr data-control protocol, so the agent reads and sets the clipboard
// without window focus. Only text is shared.

type wlClipboard struct {
	env     []string
	paste   string
	copy    string
	watch   *exec.Cmd
	changes chan string

	mu   sync.Mutex
	last string // last text set or forwarded; suppresses echoes
}

// waylandEnv returns the environment for Wayland clients, finding the
// session socket when the agent (a systemd user service) lacks it.
func waylandEnv() ([]string, error) {
	env := os.Environ()
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return env, nil
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
		env = append(env, "XDG_RUNTIME_DIR="+dir)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "wayland-*"))
	for _, m := range matches {
		if strings.HasSuffix(m, ".lock") {
			continue
		}
		if st, err := os.Stat(m); err == nil && st.Mode()&os.ModeSocket != 0 {
			return append(env, "WAYLAND_DISPLAY="+filepath.Base(m)), nil
		}
	}
	return nil, errors.New("no Wayland session for the clipboard")
}

// startWlClipboard watches the clipboard. It returns nil when wl-clipboard
// or a Wayland session is missing (the session then has no clipboard).
func startWlClipboard() *wlClipboard {
	paste, err1 := exec.LookPath("wl-paste")
	copyBin, err2 := exec.LookPath("wl-copy")
	env, err3 := waylandEnv()
	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}
	c := &wlClipboard{env: env, paste: paste, copy: copyBin, changes: make(chan string, 4)}
	// Each change prints the text as one base64 line; the first line is
	// the clipboard at session start and is not sent.
	c.watch = exec.Command(paste, "--no-newline", "--type", "text", "--watch", "sh", "-c", "base64 -w0; echo")
	c.watch.Env = env
	// Ends with the agent even if the agent is killed.
	c.watch.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	out, err := c.watch.StdoutPipe()
	if err != nil {
		return nil
	}
	if err := c.watch.Start(); err != nil {
		return nil
	}
	go func() {
		defer close(c.changes)
		r := bufio.NewReaderSize(out, 64<<10)
		first := true
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if len(line) > MaxClipboard*4/3+8 {
				continue
			}
			b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
			if err != nil {
				continue
			}
			text := string(b)
			c.mu.Lock()
			echo := text == c.last
			c.last = text
			c.mu.Unlock()
			if first {
				first = false
				continue
			}
			if echo || text == "" {
				continue
			}
			select {
			case c.changes <- text:
			default: // the viewer is slow; newer text follows
			}
		}
	}()
	return c
}

func (c *wlClipboard) ClipboardChanges() <-chan string { return c.changes }

func (c *wlClipboard) SetClipboard(text string) error {
	c.mu.Lock()
	if text == c.last {
		c.mu.Unlock()
		return nil
	}
	c.last = text
	c.mu.Unlock()
	cmd := exec.Command(c.copy, "--type", "text/plain;charset=utf-8")
	cmd.Env = c.env
	cmd.Stdin = strings.NewReader(text)
	done := make(chan error, 1)
	go func() { done <- cmd.Run() }() // wl-copy returns once it serves in the background
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		return errors.New("setting the clipboard timed out")
	}
}

func (c *wlClipboard) Close() {
	if c.watch != nil && c.watch.Process != nil {
		_ = c.watch.Process.Kill()
		_ = c.watch.Wait()
	}
}

// clipSource adds the desktop clipboard to a capture source.
type clipSource struct {
	Source
	clip *wlClipboard
}

func (s *clipSource) ClipboardChanges() <-chan string { return s.clip.ClipboardChanges() }
func (s *clipSource) SetClipboard(t string) error     { return s.clip.SetClipboard(t) }
func (s *clipSource) Close() error {
	s.clip.Close()
	return s.Source.Close()
}

// withDesktopClipboard shares the Wayland clipboard when available.
func withDesktopClipboard(src Source) Source {
	c := startWlClipboard()
	if c == nil {
		return src
	}
	cs := &clipSource{Source: src, clip: c}
	if cur, ok := src.(CursorSource); ok {
		return &clipCursorSource{clipSource: cs, cur: cur}
	}
	return cs
}

// clipCursorSource keeps a wrapped source's cursor updates visible.
type clipCursorSource struct {
	*clipSource
	cur CursorSource
}

func (s *clipCursorSource) CursorUpdates() <-chan Cursor { return s.cur.CursorUpdates() }
