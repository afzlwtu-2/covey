// Package devmode is Covey's Developer Mode: an owner switch that lets this device's own Termux and paired devices with terminal access read the app's logs and errors and drive its screens, in debug and release builds alike.
package devmode

import (
	"bufio"
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	// FlagFile holds the switch; the app's developer server starts only while it is on.
	FlagFile = "developer-mode.json"
	// SocketFile is where the running app's developer server listens (inside the 0700 state
	// directory, so only this app's user, including its Termux, can connect).
	SocketFile = "dev.sock"
	// Path is the agent endpoint paired devices use.
	Path = "/v1/dev"
	// MaxResponse bounds a reply; a full-resolution screenshot fits comfortably.
	MaxResponse = 48 << 20
)

// ErrOff means Developer Mode is switched off on this device.
var ErrOff = errors.New("developer mode is off on this device; turn it on in Settings → Diagnostics")

// ErrAppNotRunning means the switch is on but the app (and so its server) is not running.
var ErrAppNotRunning = errors.New("the Covey app is not running on this device; open it to use developer controls")

// Flag is the stored switch.
type Flag struct {
	Enabled bool  `json:"enabled"`
	Since   int64 `json:"since,omitempty"`
}

// Read returns the switch; a missing or unreadable file means off.
func Read(state string) Flag {
	var f Flag
	raw, err := os.ReadFile(filepath.Join(state, FlagFile))
	if err == nil {
		_ = json.Unmarshal(raw, &f)
	}
	return f
}

// Enabled reports whether Developer Mode is on.
func Enabled(state string) bool { return Read(state).Enabled }

// Set turns Developer Mode on or off.
func Set(state string, on bool) (Flag, error) {
	f := Flag{Enabled: on}
	if on {
		f.Since = time.Now().UnixMilli()
		if old := Read(state); old.Enabled && old.Since > 0 {
			f.Since = old.Since
		}
	}
	raw, _ := json.Marshal(f)
	path := filepath.Join(state, FlagFile)
	tmp, err := os.CreateTemp(state, ".developer-mode-*")
	if err != nil {
		return f, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return f, err
	}
	if err := errors.Join(tmp.Chmod(0o600), tmp.Close()); err != nil {
		return f, err
	}
	return f, os.Rename(tmp.Name(), path)
}

// Request is one developer operation: "op" plus its arguments.
type Request map[string]any

// Op returns the request's operation name.
func (r Request) Op() string {
	op, _ := r["op"].(string)
	return op
}

// Handle runs one request on this device. Logs and status are answered here; every other
// operation goes to the app's developer server.
func Handle(ctx context.Context, state string, req Request) (json.RawMessage, error) {
	flag := Read(state)
	switch req.Op() {
	case "status":
		out := map[string]any{"enabled": flag.Enabled, "since": flag.Since, "platform": runtime.GOOS}
		if flag.Enabled {
			if app, err := callApp(ctx, state, Request{"op": "ping"}); err == nil {
				out["app"] = app
			} else {
				out["app_error"] = err.Error()
			}
		}
		return json.Marshal(out)
	case "":
		return nil, errors.New("missing op")
	}
	if !flag.Enabled {
		return nil, ErrOff
	}
	if req.Op() == "logs" {
		lines, err := Logs(ctx, intArg(req, "lines", 300), stringArg(req, "grep"))
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"lines": lines})
	}
	return callApp(ctx, state, req)
}

func callApp(ctx context.Context, state string, req Request) (json.RawMessage, error) {
	var d gwsocket.Dialer
	conn, err := d.DialContext(ctx, "unix", filepath.Join(state, SocketFile))
	if err != nil {
		return nil, ErrAppNotRunning
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return nil, err
	}
	reply, err := bufio.NewReaderSize(conn, 64<<10).ReadBytes('\n')
	if err != nil && len(reply) == 0 {
		return nil, fmt.Errorf("the app's developer server did not answer: %w", err)
	}
	if len(reply) > MaxResponse {
		return nil, errors.New("reply too large")
	}
	reply = bytes.TrimSpace(reply)
	var failed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(reply, &failed) == nil && failed.Error != "" {
		return nil, errors.New(failed.Error)
	}
	return reply, nil
}

// Logs returns the newest system log lines this app's user may read: on Android logcat
// shows the app, its agent and its Termux processes (one user ID); on Linux the user
// journal's Covey lines.
func Logs(ctx context.Context, lines int, pattern string) ([]string, error) {
	lines = min(max(lines, 1), 5000)
	var re *regexp.Regexp
	if pattern != "" {
		var err error
		if re, err = regexp.Compile(pattern); err != nil {
			return nil, fmt.Errorf("grep: %w", err)
		}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "android":
		// With a filter, read more so the match count is useful.
		n := lines
		if re != nil {
			n = 20000
		}
		cmd = exec.CommandContext(ctx, "/system/bin/logcat", "-d", "-v", "threadtime", "-t", fmt.Sprint(n))
		cmd.Env = cleanEnv()
	case "linux":
		cmd = exec.CommandContext(ctx, "journalctl", "--user", "--no-pager", "-o", "short-iso", "-n", "20000")
	default:
		return nil, errors.New("system logs are not available on " + runtime.GOOS)
	}
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("read logs: %w", err)
	}
	all := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	kept := all[:0]
	for _, l := range all {
		if l == "" {
			continue
		}
		if runtime.GOOS == "linux" && re == nil && !strings.Contains(strings.ToLower(l), "covey") {
			continue
		}
		if re != nil && !re.MatchString(l) {
			continue
		}
		kept = append(kept, l)
	}
	if len(kept) > lines {
		kept = kept[len(kept)-lines:]
	}
	return kept, nil
}

// cleanEnv drops Termux's library settings so Android's logcat loads its own libraries.
func cleanEnv() []string {
	env := os.Environ()
	out := env[:0]
	for _, e := range env {
		if !strings.HasPrefix(e, "LD_LIBRARY_PATH=") && !strings.HasPrefix(e, "LD_PRELOAD=") {
			out = append(out, e)
		}
	}
	return out
}

func intArg(r Request, key string, def int) int {
	switch v := r[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return def
}

func stringArg(r Request, key string) string {
	s, _ := r[key].(string)
	return s
}
