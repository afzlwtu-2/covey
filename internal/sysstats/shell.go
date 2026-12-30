// A persistent privileged shell for Android readouts: `su` (live root) or the app's shell-user socket (Shizuku, root as uid 2000, Local ADB).
package sysstats

import (
	"bufio"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// shell is one long-lived sh the readout writes commands to, as the app's stats shell
// does, so a viewer costs no su or Shizuku start per sample.
type shell struct {
	mode    string // "root", "shizuku", "adb", or "shell" when the app did not say
	started time.Time
	cpuOK   bool
	gpu     gpuSrc

	w      io.Writer
	lines  chan string
	stop   func()
	once   sync.Once
	closed chan struct{}
}

func (s *shell) close() {
	s.once.Do(func() {
		close(s.closed)
		s.stop()
	})
}

// stopped reports whether the shell has been closed.
func (s *shell) stopped() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// newShell starts reading lines from r (trimmed, blank ones dropped).
func newShell(mode string, w io.Writer, r io.Reader, stop func()) *shell {
	s := &shell{mode: mode, started: time.Now(), w: w, lines: make(chan string, 64), stop: stop, closed: make(chan struct{})}
	go func() {
		defer close(s.lines)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 4096), 1<<20)
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" {
				s.lines <- l
			}
		}
	}()
	return s
}

var errShellGone = errors.New("privileged shell closed")

// run sends cmd and returns its output lines; any failure or timeout ends the shell.
func (s *shell) run(ctx context.Context, cmd string) ([]string, error) {
	const end = "@@STAT_END"
	if _, err := io.WriteString(s.w, cmd+"\necho '"+end+"'\n"); err != nil {
		s.close()
		return nil, err
	}
	var out []string
	for {
		select {
		case l, ok := <-s.lines:
			if !ok {
				s.close()
				return nil, errShellGone
			}
			if l == end {
				return out, nil
			}
			out = append(out, l)
		case <-ctx.Done():
			s.close()
			return nil, ctx.Err()
		}
	}
}

// init asks who the shell runs as, whether it can read /proc/stat and which GPU counter it
// can read. want is the uid a valid shell must report ("" for any).
func (s *shell) init(ctx context.Context, want string) error {
	lines, err := s.run(ctx, "id -u; if [ -r /proc/stat ]; then echo '@@CPU:ok'; fi; "+gpuInitScript)
	if err != nil {
		return err
	}
	uid := ""
	for _, l := range lines {
		if uid == "" && isDigits(l) {
			uid = l
		}
		if l == "@@CPU:ok" {
			s.cpuOK = true
		}
	}
	s.gpu = parseGPUInit(lines)
	if uid == "" || (want != "" && uid != want) {
		s.close()
		return fmt.Errorf("privileged shell runs as uid %q", uid)
	}
	return nil
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// startRoot runs su (the app's own root grant) and checks it really is uid 0.
func startRoot(ctx context.Context, su string) (*shell, error) {
	cmd := exec.Command(su)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	s := newShell("root", stdin, stdout, func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		<-done
	})
	if err := s.init(ctx, "0"); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// The shell-user socket's frames (cmd/covey-core/shell_user.go, ShellUserServer.kt).
const (
	frameRequest = 'R'
	frameStdin   = 'I'
	frameStdout  = 'O'
	frameFail    = 'F'
	frameExit    = 'C'
	frameMode    = 'M' // app: which access runs the command ("shizuku", "root", "adb")
	frameMax     = 1 << 20
)

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if _, err := w.Write(append(hdr[:], payload...)); err != nil {
		return err
	}
	return nil
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > frameMax {
		return 0, nil, fmt.Errorf("frame of %d bytes is too large", n)
	}
	p := make([]byte, n)
	_, err := io.ReadFull(r, p)
	return hdr[0], p, err
}

// stdinFrames turns writes into stdin frames.
type stdinFrames struct{ c net.Conn }

func (f stdinFrames) Write(p []byte) (int, error) {
	if err := writeFrame(f.c, frameStdin, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// startShellUser opens sh through the app's shell-user socket, which picks Shizuku, root
// (as uid 2000) or Local ADB from the owner's settings and refuses when none is on.
func startShellUser(ctx context.Context, socket string) (*shell, error) {
	var d gwsocket.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	req, _ := json.Marshal(map[string]any{"argv": []string{"/system/bin/sh"}, "cwd": "/data/local/tmp"})
	// An app that refuses at once may have closed already; its reason is still there to read.
	sent := writeFrame(c, frameRequest, req)
	pr, pw := io.Pipe()
	var mu sync.Mutex
	mode, failure := "", ""
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			kind, p, err := readFrame(c)
			if err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			switch kind {
			case frameMode:
				mu.Lock()
				mode = string(p)
				mu.Unlock()
			case frameStdout:
				if _, err := pw.Write(p); err != nil {
					return
				}
			case frameFail:
				mu.Lock()
				failure = string(p)
				mu.Unlock()
			case frameExit:
				_ = pw.Close()
				return
			}
		}
	}()
	var started atomic.Bool
	s := newShell("", stdinFrames{c}, pr, func() {
		if !started.Load() {
			select {
			case <-ended: // the reason for a refusal has been read
			case <-ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
		_ = c.Close()
		_ = pr.Close()
	})
	err = sent
	if err == nil {
		err = s.init(ctx, "")
	}
	if err != nil {
		s.close()
		mu.Lock()
		defer mu.Unlock()
		if failure != "" {
			return nil, errors.New(failure)
		}
		return nil, err
	}
	started.Store(true)
	mu.Lock()
	switch mode {
	case "root", "shizuku", "adb":
		s.mode = mode
	default:
		s.mode = "shell" // an app without the mode frame
	}
	mu.Unlock()
	return s, nil
}
