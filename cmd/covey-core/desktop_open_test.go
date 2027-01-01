//go:build linux && !android && (!slim || agents || mcp)

// Checks opening a page on the desktop from an agent without a screen: its environment, a failing launcher and that the address stays out of errors.
package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenOnDesktop(t *testing.T) {
	bin := t.TempDir()
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	seen := filepath.Join(t.TempDir(), "seen")
	script("systemctl", "printf 'DISPLAY=:7\\nWAYLAND_DISPLAY=wayland-9\\nPATH=/nowhere\\nXDG_CURRENT_DESKTOP=COSMIC\\n'\n")
	// Like the real one in a scope: it runs the command itself and returns its exit code.
	script("systemd-run", "echo \"run $*\" >> "+seen+"\nwhile [ \"$1\" != -- ]; do shift; done; shift; exec \"$@\"\n")
	script("xdg-open", "echo \"$WAYLAND_DISPLAY $XDG_CURRENT_DESKTOP $1\" >> "+seen+"\n")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	for _, name := range desktopSession {
		t.Setenv(name, "")
	}
	const url = "http://localhost:3000/?token=secret"
	if err := openOnDesktop(context.Background(), url); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(seen)
	if got := string(b); !strings.Contains(got, "wayland-9 COSMIC "+url) || !strings.Contains(got, "--scope") || !strings.Contains(got, "--description=Covey opens a page") {
		t.Fatalf("launched as %q", got)
	}

	// The report's case: xdg-open exits with 3 and the agent was told that all went well.
	script("xdg-open", "exit 3\n")
	if err := openOnDesktop(context.Background(), url); err == nil || !strings.Contains(err.Error(), "no web browser") {
		t.Fatal(err)
	}
	script("xdg-open", "echo \"cannot show $1\" >&2; exit 4\n")
	if err := openOnDesktop(context.Background(), url); err == nil || !strings.Contains(err.Error(), "cannot show the page") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	// A launcher that stays is the browser.
	was := openerWait
	openerWait = 200 * time.Millisecond
	t.Cleanup(func() { openerWait = was })
	script("xdg-open", "sleep 2\n")
	if err := openOnDesktop(context.Background(), url); err != nil {
		t.Fatal(err)
	}
}
