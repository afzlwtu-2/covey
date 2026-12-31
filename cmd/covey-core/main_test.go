// Keeps the package's tests off the real desktop: no session bus and no user systemd, so a test never restarts or queries the owner's running covey-agent.
package main

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if role := os.Getenv("COVEY_TEST_ROLE"); role != "" {
		// The test binary stands in for an agent CLI and its helpers (cli_e2e_test.go).
		os.Exit(cliTestRole(role))
	}
	// systemctl --user reaches the user manager through $XDG_RUNTIME_DIR/systemd/private even
	// without a session bus; an empty runtime folder leaves it nothing to talk to.
	runtime, err := os.MkdirTemp("", "covey-core-test-runtime-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.Chmod(runtime, 0o700)
	os.Setenv("XDG_RUNTIME_DIR", runtime)
	os.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	desktopAlertAsync = desktopAlert
	desktopChimeAsync = func(string, int, func()) {}
	code := m.Run()
	_ = os.RemoveAll(runtime)
	os.Exit(code)
}

// A test that updates agent binaries would otherwise restart the owner's agent (and its chats).
func TestUserSystemdIsOutOfReach(t *testing.T) {
	if unitActive() {
		t.Fatal("tests can reach the user's covey-agent.service")
	}
}
