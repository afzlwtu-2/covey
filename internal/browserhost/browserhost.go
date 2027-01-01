// Package browserhost finds or starts the browser an agent drives over the Chrome DevTools Protocol on this device: Covey's built-in browser on Android (its CDP bridge on 127.0.0.1:9222, on while Browser → Agent control is on), or on Linux a Chromium, Chrome, Edge or Brave that Covey starts headless (or visible) with its own clean profile or with a copy of the owner's signed-in profile (accounts).
package browserhost

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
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
var Candidates = []string{"chromium", "chromium-browser", "google-chrome-stable", "google-chrome", "microsoft-edge-stable", "brave-origin", "brave-origin-browser", "brave-browser", "brave"}

var mu sync.Mutex

// Options choose the browser Covey starts on Linux.
type Options struct {
	// Visible asks for a window instead of headless (when a display is available).
	Visible bool `json:"visible,omitempty"`
	// Accounts starts it from a copy of the owner's signed-in profile instead of Covey's clean
	// one, so sites the owner is logged in to stay logged in.
	Accounts bool `json:"accounts,omitempty"`
	// Browser picks chromium, chrome, edge, brave-origin, brave or firefox for Accounts (default: the one
	// used last). Firefox's cookies run in a Chromium (see firefox.go).
	Browser string `json:"browser,omitempty"`
	// Profile is the browser's profile folder for Accounts ("Default", "Profile 1"; default:
	// the one used last).
	Profile string `json:"profile,omitempty"`
}

func (o Options) dir(state string) string {
	if !o.Accounts {
		return filepath.Join(state, "browser")
	}
	return filepath.Join(state, "browser-accounts")
}

func accountsDir(state string, src AccountsSource) string {
	if src.Cookies {
		return firefoxDir(state)
	}
	return Options{Accounts: true}.dir(state)
}

// browserDirs are the folders of every browser Covey starts here.
func browserDirs(state string) []string {
	return []string{Options{}.dir(state), Options{Accounts: true}.dir(state), firefoxDir(state)}
}

// Endpoint returns the host:port of a CDP endpoint on this device. On Linux it starts a
// browser when none of Covey's runs; visible asks for a window instead of headless (only when a
// display is available).
func Endpoint(ctx context.Context, state string, visible bool) (string, error) {
	return EndpointWith(ctx, state, Options{Visible: visible})
}

// EndpointWith is Endpoint with every option. On Android the built-in browser is the owner's
// own (its sign-ins persist), so Accounts changes nothing there.
func EndpointWith(ctx context.Context, state string, o Options) (string, error) {
	if runtime.GOOS == "android" {
		if alive(ctx, AndroidCDP) {
			return AndroidCDP, nil
		}
		return "", ErrAndroidOff
	}
	mu.Lock()
	defer mu.Unlock()
	MarkUsed(state)
	dir := o.dir(state)
	if !o.Accounts {
		if addr, ok := running(ctx, dir); ok {
			return addr, nil
		}
		bin, err := Find()
		if err != nil {
			return "", err
		}
		return start(ctx, dir, bin, o.Visible, false, nil)
	}
	src, err := FindAccounts(o.Browser, o.Profile)
	if err != nil {
		return "", err
	}
	dir = accountsDir(state, src)
	if addr, ok := running(ctx, dir); ok {
		if cur, err := readSource(dir); err == nil && cur.Browser == src.Browser && cur.Profile == src.Profile {
			if src.Cookies {
				_, _ = loadFirefoxCookies(ctx, state, addr, src.Data) // what Firefox changed meanwhile
			}
			return addr, nil
		}
		stopDir(dir) // another profile: start again with the one asked for
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if src.Cookies {
		// A Chromium with its own lasting profile; Firefox's cookies come over CDP.
		addr, err := start(ctx, dir, src.Bin, o.Visible, false, nil)
		if err != nil {
			return "", err
		}
		_ = writeSource(dir, src)
		if s := loadSync(state, src.Data); s.Pending > 0 {
			_, _ = syncFirefox(ctx, state, addr, src.Data) // last session's refreshed tokens
		}
		if _, err := loadFirefoxCookies(ctx, state, addr, src.Data); err != nil {
			return addr, fmt.Errorf("reading Firefox's cookies: %w", err)
		}
		return addr, nil
	}
	if err := copyProfile(src, filepath.Join(dir, "profile")); err != nil {
		return "", fmt.Errorf("copying the %s profile: %w", src.Browser, err)
	}
	addr, err := start(ctx, dir, src.Bin, o.Visible, true, []string{"--profile-directory=" + src.Profile})
	if err == nil {
		_ = writeSource(dir, src)
	}
	return addr, err
}

// Running reports Covey's browser on this device without starting one.
func Running(ctx context.Context, state string) (string, bool) {
	if runtime.GOOS == "android" {
		return AndroidCDP, alive(ctx, AndroidCDP)
	}
	return running(ctx, filepath.Join(state, "browser"))
}

// Stop ends the browsers Covey started on Linux (the clean one and the signed-in ones),
// writing refreshed Firefox cookies back first.
func Stop(state string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	_, _ = SyncFirefox(ctx, state)
	cancel()
	mu.Lock()
	defer mu.Unlock()
	for _, dir := range browserDirs(state) {
		stopDir(dir)
	}
	return nil
}

// stopDir ends the browser of dir and waits until its processes are gone: they still write to the
// profile while they stop, and the next start needs it free.
func stopDir(dir string) {
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		return
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)
		if !groupEnded(pid, 5*time.Second) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			groupEnded(pid, time.Second)
		}
	}
	_ = os.Remove(filepath.Join(dir, "pid"))
	_ = os.Remove(filepath.Join(dir, "profile", "DevToolsActivePort"))
}

// groupEnded waits up to limit for the last process of the group.
func groupEnded(pgid int, limit time.Duration) bool {
	for end := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(-pgid, 0) != nil { // no such group, or no longer ours
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

func alive(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/json/version", nil)
	if err != nil {
		return false
	}
	res, err := gwsocket.HTTPClient(0).Do(req)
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

func start(ctx context.Context, dir, bin string, visible, accounts bool, extra []string) (string, error) {
	profile := filepath.Join(dir, "profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", err
	}
	_ = os.Remove(filepath.Join(profile, "DevToolsActivePort"))
	env := DesktopEnv(os.Environ())
	headless := !visible || !HasDisplay(env)
	args := launchArgs(profile, headless, envOf(env, "WAYLAND_DISPLAY") != "", accounts, extra)
	MarkUsed(filepath.Dir(dir))
	addr, _, err := launch(ctx, dir, bin, args, env)
	if err != nil && errors.Is(err, errNoPort) {
		err = fmt.Errorf("%s did not open its DevTools port%s; see %s", filepath.Base(bin), lastWords(dir), filepath.Join(dir, "browser.log"))
	}
	return addr, err
}

// lastWords is what the browser said when it gave up (": …"), so the error names the cause.
func lastWords(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "browser.log"))
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, ":FATAL:") {
			if i := strings.Index(line, "] "); i >= 0 {
				line = line[i+2:]
			}
			return ": " + strings.ToValidUTF8(line[:min(len(line), 300)], "")
		}
	}
	return ""
}

// gpuFlags make Chromium render on the device's GPU (an Intel iGPU through Mesa, or a
// discrete card). Headless Chromium otherwise draws WebGL and pages on the CPU through
// SwiftShader: a Flutter preview left open drew 566-750% CPU that way (2026-12-19). A
// full-window WebGL animation measured 627% CPU on SwiftShader and 57% on the ProBook's Iris
// Xe with these flags. Without a usable GPU Chromium falls back to SwiftShader by itself.
var gpuFlags = []string{"--enable-gpu", "--ignore-gpu-blocklist", "--enable-gpu-rasterization"}

// launchArgs is the browser's command line after the binary.
func launchArgs(profile string, headless, wayland, accounts bool, extra []string) []string {
	args := []string{"--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1", "--user-data-dir=" + profile,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking"}
	if !accounts {
		// The clean profile keeps nothing secret; the accounts copy must read the owner's
		// cookies, which the desktop keyring encrypts.
		args = append(args, "--password-store=basic")
	}
	args = append(args, gpuFlags...)
	if headless {
		args = append(args, "--headless=new", "--window-size=1280,900")
	} else if wayland {
		args = append(args, "--ozone-platform-hint=auto")
	}
	args = append(args, extra...)
	return append(args, "about:blank")
}

var errNoPort = errors.New("no DevTools port")

// launch starts bin and waits for its DevTools port; exited says it ended before opening one.
func launch(ctx context.Context, dir, bin string, args, env []string) (string, bool, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	logf, _ := os.OpenFile(filepath.Join(dir, "browser.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		return "", true, err
	}
	if logf != nil {
		_ = logf.Close()
	}
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if addr, ok := running(ctx, dir); ok {
			return addr, false, nil
		}
		select {
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-done:
			if addr, ok := running(ctx, dir); ok {
				return addr, false, nil
			}
			_ = os.Remove(filepath.Join(dir, "pid"))
			return "", true, errNoPort
		case <-time.After(200 * time.Millisecond):
		}
	}
	return "", false, errNoPort
}
