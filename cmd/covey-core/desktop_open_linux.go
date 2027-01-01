//go:build linux && !android && (!slim || agents || mcp)

// Shows a web page in the desktop's browser for an agent, whose service has no screen of its own, and says when that did not work.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"covey/internal/browserhost"
)

// desktopSession are the variables that lead to the owner's screen and browser.
var desktopSession = []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE", "DESKTOP_SESSION", "XDG_DATA_DIRS", "BROWSER"}

// openerWait is how long the browser's launcher may take to fail. One that still runs then is
// the browser itself.
var openerWait = 6 * time.Second

func desktopOpener() func(context.Context, string) error { return openOnDesktop }

// openOnDesktop opens url with the desktop's own launcher. It runs in a scope of its own, so a
// browser it starts outlives the agent's service, and the address is never written to a log.
func openOnDesktop(ctx context.Context, url string) error {
	env := browserhost.DesktopEnv(withDesktopSession(ctx, os.Environ()))
	if !browserhost.HasDisplay(env) {
		return errors.New("nobody is signed in to a desktop on this device")
	}
	argv := []string{"xdg-open", url}
	if _, err := exec.LookPath(argv[0]); err != nil {
		return errors.New("xdg-open is not installed (package xdg-utils)")
	}
	if run, err := exec.LookPath("systemd-run"); err == nil {
		argv = append([]string{run, "--user", "--scope", "--quiet", "--collect", "--description=Covey opens a page", "--"}, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...) // never tied to ctx: the browser stays open
	cmd.Env = env
	out, err := os.CreateTemp("", "covey-open-*")
	if err != nil {
		return err
	}
	defer out.Close()
	_ = os.Remove(out.Name())
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(openerWait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	text := make([]byte, 2048)
	n, _ := out.ReadAt(text, 0)
	return openerError(err, string(text[:n]), url)
}

// openerError says why the launcher failed, without the address (it may hold a token).
func openerError(err error, text, url string) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		return errors.New("the desktop has no web browser set up")
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, url, "the page")), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return fmt.Errorf("the browser did not start: %s", last)
	}
	return fmt.Errorf("the browser did not start: %w", err)
}

// withDesktopSession adds what the signed-in desktop told the user's service manager.
func withDesktopSession(ctx context.Context, env []string) []string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "show-environment")
	cmd.Env = browserhost.DesktopEnv(env) // finds the session bus
	out, err := cmd.Output()
	if err != nil {
		return env
	}
	return addSession(env, out)
}

func addSession(env []string, session []byte) []string {
	have := map[string]bool{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		have[name] = have[name] || value != ""
	}
	for line := range bytes.Lines(session) {
		name, value, ok := strings.Cut(strings.TrimRight(string(line), "\n"), "=")
		// A value in $'…' quotes has unusual characters; none of these has them.
		if !ok || value == "" || strings.HasPrefix(value, "$'") || have[name] {
			continue
		}
		for _, want := range desktopSession {
			if name == want {
				env = append(env, name+"="+value)
			}
		}
	}
	return env
}
