// shell_user.go is `covey shell-user` (the `shudo` command): it runs a command as Android's shell user through the Covey app's Shizuku, root or Local ADB access.
package main

import (
	gwsocket "covey/internal/netgw/socket"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// The Covey app listens on STATE/shell-user.sock and accepts only its own UID,
// which is also the UID of its Termux. Every frame is a type byte, a big-endian
// uint32 length and the payload.
const (
	shellUserSocket = "shell-user.sock"

	shellFrameRequest = 'R' // client: JSON {"argv": [...], "cwd": "..."}
	shellFrameStdin   = 'I' // client: stdin bytes
	shellFrameEOF     = 'E' // client: stdin closed
	shellFrameKill    = 'K' // client: stop the command (Ctrl-C)
	shellFrameStdout  = 'O' // app: stdout bytes
	shellFrameStderr  = 'X' // app: stderr bytes
	shellFrameFail    = 'F' // app: why the command could not start
	shellFrameExit    = 'C' // app: exit status, uint32

	shellFrameMax = 1 << 20
)

type shellUserRequest struct {
	Argv []string `json:"argv"`
	Cwd  string   `json:"cwd,omitempty"`
}

func shellUserUsage(w io.Writer) {
	fmt.Fprintln(w, `usage: shudo COMMAND [ARGS...]
Runs COMMAND on this phone as Android's shell user (uid 2000), like "adb shell COMMAND".
Covey runs it through Shizuku when Covey is allowed there, through root ("su 2000"),
or over Settings > Local ADB ("adb shell") when neither is available.
Pipes and redirections run in your shell: "shudo pm list packages | grep covey".
Run a whole pipeline as the shell user with: shudo sh -c '...'
Turn it off in Settings: Shizuku features / Root features, "Shell-user commands".`)
}

// shellUserCommand runs args and returns the exit status to use.
func shellUserCommand(state string, args []string) int {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		shellUserUsage(os.Stdout)
		return 0
	}
	conn, err := gwsocket.DialTimeout("unix", filepath.Join(state, shellUserSocket), 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shudo: the Covey app is not running, or this version has no shell-user commands (%v)\n", err)
		return 1
	}
	defer conn.Close()
	cwd, _ := os.Getwd()
	return runShellUser(conn, shellUserRequest{Argv: args, Cwd: cwd}, os.Stdin, os.Stdout, os.Stderr, shellUserSignals())
}

func shellUserSignals() <-chan os.Signal {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return ch
}

type shellFrameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *shellFrameWriter) send(kind byte, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeShellFrame(f.w, kind, payload)
}

func writeShellFrame(w io.Writer, kind byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readShellFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > shellFrameMax {
		return 0, nil, fmt.Errorf("frame of %d bytes is too large", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return hdr[0], payload, nil
}

// runShellUser sends the request, forwards stdin and signals, and copies the
// command's output until the app reports its exit status.
func runShellUser(conn io.ReadWriter, req shellUserRequest, stdin io.Reader, stdout, stderr io.Writer, signals <-chan os.Signal) int {
	if req.Argv == nil {
		req.Argv = []string{}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		fmt.Fprintf(stderr, "shudo: %v\n", err)
		return 1
	}
	out := &shellFrameWriter{w: conn}
	refused := func() int {
		fmt.Fprintln(stderr, "shudo: Covey refused the connection; only Covey's own Termux can use shudo")
		return 1
	}
	if err := out.send(shellFrameRequest, raw); err != nil {
		return refused()
	}
	answered := false
	if stdin != nil {
		go func() {
			buf := make([]byte, 32*1024)
			for {
				n, err := stdin.Read(buf)
				if n > 0 && out.send(shellFrameStdin, buf[:n]) != nil {
					return
				}
				if err != nil {
					_ = out.send(shellFrameEOF, nil)
					return
				}
			}
		}()
	}
	if signals != nil {
		go func() {
			seen := 0
			for range signals {
				seen++
				_ = out.send(shellFrameKill, nil)
				// A second Ctrl-C gives up on an app that does not answer.
				if c, ok := conn.(io.Closer); ok && seen > 1 {
					_ = c.Close()
				}
			}
		}()
	}
	for {
		kind, payload, err := readShellFrame(conn)
		if err != nil {
			if !answered {
				return refused()
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				fmt.Fprintln(stderr, "shudo: Covey closed the connection before the command finished")
			} else {
				fmt.Fprintf(stderr, "shudo: %v\n", err)
			}
			return 1
		}
		answered = true
		switch kind {
		case shellFrameStdout:
			_, _ = stdout.Write(payload)
		case shellFrameStderr:
			_, _ = stderr.Write(payload)
		case shellFrameFail:
			fmt.Fprintf(stderr, "shudo: %s\n", payload)
		case shellFrameExit:
			if len(payload) != 4 {
				return 1
			}
			return int(binary.BigEndian.Uint32(payload))
		}
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
