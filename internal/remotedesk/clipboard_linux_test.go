//go:build linux && !android

package remotedesk

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Runs against a real Wayland compositor with data-control, for example
// headless sway: DEVICEBRIDGE_TEST_WAYLAND=1 with WAYLAND_DISPLAY and
// XDG_RUNTIME_DIR pointing at it. It changes that compositor's clipboard.
func TestWaylandClipboardLive(t *testing.T) {
	if os.Getenv("DEVICEBRIDGE_TEST_WAYLAND") != "1" {
		t.Skip("set DEVICEBRIDGE_TEST_WAYLAND=1 with a disposable compositor")
	}
	c := startWlClipboard()
	if c == nil {
		t.Fatal("wl-clipboard or the Wayland session is unavailable")
	}
	defer c.Close()
	time.Sleep(300 * time.Millisecond) // initial watch event

	// Viewer → host: the host clipboard changes, and that is not echoed.
	if err := c.SetClipboard("from viewer ✓"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("wl-paste", "--no-newline").Output()
	if err != nil || string(out) != "from viewer ✓" {
		t.Fatalf("host clipboard = %q, %v", out, err)
	}
	select {
	case got := <-c.ClipboardChanges():
		t.Fatalf("echoed %q back to the viewer", got)
	case <-time.After(500 * time.Millisecond):
	}

	// Host → viewer: a copy made on the host is reported.
	cp := exec.Command("wl-copy")
	cp.Stdin = strings.NewReader("copied on host\nline 2")
	if err := cp.Run(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-c.ClipboardChanges():
		if got != "copied on host\nline 2" {
			t.Fatalf("change = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no clipboard change reported")
	}
}
