// Package browserhost finds or starts the browser an agent drives over the Chrome DevTools Protocol on this device: Covey's built-in browser on Android (its CDP bridge on 127.0.0.1:9222, on while Browser → Agent control is on), or on Linux a Chromium, Chrome, Edge or Brave that Covey starts headless (or visible) with its own profile.
package browserhost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// AndroidCDP is the built-in browser's CDP bridge (TerminalBrowser.kt CDP_PORT).
const AndroidCDP = "127.0.0.1:9222"

// ErrAndroidOff says how to turn the built-in browser's agent control on.
var ErrAndroidOff = errors.New("Covey's built-in browser does not accept agents on this device: in Covey open a terminal's or chat's browser pane, ⋮ → Agent control (CDP), then try again")

// Candidates are the browsers tried on Linux, in order.
var Candidates = []string{"chromium", "chromium-browser", "google-chrome-stable", "google-chrome", "microsoft-edge-stable", "brave-browser", "brave"}

var mu sync.Mutex

// Endpoint returns the host:port of a CDP endpoint on this device. On Linux it starts a
// browser when none of Covey's runs; visible asks for a window instead of headless (only when a
// display is available).
func Endpoint(ctx context.Context, state string, visible bool) (string, error) {
	if runtime.GOOS == "android" {
		if alive(ctx, AndroidCDP) {
			return AndroidCDP, nil
		}
		return "", ErrAndroidOff
	}
	mu.Lock()
	defer mu.Unlock()
	dir := filepath.Join(state, "browser")
	if addr, ok := running(ctx, dir); ok {
		return addr, nil
	}
	return start(ctx, dir, visible)
}

// Running reports Covey's browser on this device without starting one.
func Running(ctx context.Context, state string) (string, bool) {
	if runtime.GOOS == "android" {
		return AndroidCDP, alive(ctx, AndroidCDP)
	}
	return running(ctx, filepath.Join(state, "browser"))
}

// Stop ends the browser Covey started on Linux.
func Stop(state string) error {
	mu.Lock()
	defer mu.Unlock()
	dir := filepath.Join(state, "browser")
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		return nil
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	_ = os.Remove(filepath.Join(dir, "pid"))
	_ = os.Remove(filepath.Join(dir, "profile", "DevToolsActivePort"))
	return nil
}

func alive(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/json/version", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	return res.StatusCode == http.StatusOK
}

func running(ctx context.Context, dir string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "profile", "DevToolsActivePort"))
	if err != nil {
		return "", false
	}
	port, _, _ := strings.Cut(string(b), "\n")
	addr := net.JoinHostPort("127.0.0.1", strings.TrimSpace(port))
	return addr, alive(ctx, addr)
}

// Find returns the first installed browser of Candidates.
func Find() (string, error) {
	for _, c := range Candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no Chromium-based browser is installed on this device (tried " + strings.Join(Candidates, ", ") + ")")
}

func start(ctx context.Context, dir string, visible bool) (string, error) {
	bin, err := Find()
	if err != nil {
		return "", err
	}
	profile := filepath.Join(dir, "profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", err
	}
	_ = os.Remove(filepath.Join(profile, "DevToolsActivePort"))
	args := []string{"--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1", "--user-data-dir=" + profile,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--password-store=basic"}
	if !visible || (os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "") {
		args = append(args, "--headless=new", "--window-size=1280,900")
	}
	args = append(args, "about:blank")
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	logf, _ := os.OpenFile(filepath.Join(dir, "browser.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	if logf != nil {
		_ = logf.Close()
	}
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	go func() { _ = cmd.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if addr, ok := running(ctx, dir); ok {
			return addr, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return "", fmt.Errorf("%s did not open its DevTools port; see %s", filepath.Base(bin), filepath.Join(dir, "browser.log"))
}
