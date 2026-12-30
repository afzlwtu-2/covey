//go:build linux && !android

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeCLI answers `connection PEER` with the given JSON.
func fakeCLI(t *testing.T, connection string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "covey-core")
	script := "#!/bin/sh\ncase \"$3\" in\nconnection) cat <<'EOF'\n" + connection + "\nEOF\n;;\nnetworks) echo '[]';;\n*) exit 3;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTrayRouteArgsMatchTheApp(t *testing.T) {
	for _, c := range []struct {
		name, network, connection string
		want                      []string
	}{
		{
			name:       "lan",
			network:    `{"interface":"wlan0","cidr":"192.168.1.23/24"}`,
			connection: `{"transport":"lan"}`,
			want:       []string{"--interface", "wlan0", "--lan-cidr", "192.168.1.23/24"},
		},
		{
			name:       "hotspot link",
			network:    `{"interface":"wlan0","cidr":"192.168.49.161/24","kind":"hotspot"}`,
			connection: `{"transport":"lan","active_link":"hotspot","endpoint":"192.168.49.1:8731"}`,
			want:       []string{"--manual-lan-context", "--interface", "wlan0", "--lan-cidr", "192.168.49.161/24", "--endpoint", "192.168.49.1:8731"},
		},
		{
			name:       "tailnet",
			network:    `{"interface":"wlan0","cidr":"10.0.0.2/24"}`,
			connection: `{"transport":"tailnet","tailnet_endpoint":"100.64.0.9:8731"}`,
			want:       []string{"--interface", "wlan0", "--lan-cidr", "10.0.0.2/24", "--transport", "tailnet", "--endpoint", "100.64.0.9:8731"},
		},
		{
			name:       "wireguard",
			network:    `{"interface":"eth0","cidr":"10.0.0.2/24"}`,
			connection: `{"transport":"wireguard","endpoint":"10.8.0.2:8731"}`,
			want:       []string{"--interface", "eth0", "--lan-cidr", "10.0.0.2/24", "--wireguard-tunnel-only", "--transport", "wireguard", "--endpoint", "10.8.0.2:8731"},
		},
		{
			name:       "adb",
			network:    `{"interface":"eth0","cidr":"10.0.0.2/24"}`,
			connection: `{"transport":"adb","adb_endpoint":"127.0.0.1:40001"}`,
			want:       []string{"--interface", "eth0", "--lan-cidr", "10.0.0.2/24", "--transport", "adb", "--endpoint", "127.0.0.1:40001"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			state := t.TempDir()
			if err := os.WriteFile(filepath.Join(state, "network.json"), []byte(c.network), 0o600); err != nil {
				t.Fatal(err)
			}
			tr := &trayApp{state: state, self: fakeCLI(t, c.connection)}
			got, err := tr.routeArgs(context.Background(), "peer")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("got  %v\nwant %v", got, c.want)
			}
		})
	}
}

func TestTrayAutostartEntry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if trayAutostartEnabled() {
		t.Fatal("enabled before writing")
	}
	if err := writeTrayAutostart("/opt/co vey/covey-core", "/home/u/.local/share/covey", "/opt/co vey/covey"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trayAutostartPath())
	if err != nil {
		t.Fatal(err)
	}
	want := `Exec="/opt/co vey/covey-core" --state "/home/u/.local/share/covey" tray --app "/opt/co vey/covey"`
	if !strings.Contains(string(data), want+"\n") || !trayAutostartEnabled() {
		t.Fatalf("entry:\n%s", data)
	}
	if got := desktopQuote(`a"b$c%d`); got != `"a\"b\$c%%d"` {
		t.Fatalf("quote %s", got)
	}
}

func TestTrayAutostartCommandAcceptsTrailingFlags(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	_, state := moduleStore(t) // the state folder is always private (0700)
	if err := trayCommand(state, []string{"autostart", "on", "--app", "/opt/covey/covey"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trayAutostartPath())
	if err != nil || !strings.Contains(string(data), `--app "/opt/covey/covey"`) {
		t.Fatalf("%s %v", data, err)
	}
	if err := trayCommand(state, []string{"--app", "/x", "autostart", "off"}); err != nil {
		t.Fatal(err)
	}
	if trayAutostartEnabled() {
		t.Fatal("still enabled")
	}
}

func TestTrayPreview(t *testing.T) {
	if got := preview("hello\n\n  world", 40); got != "hello world" {
		t.Fatal(got)
	}
	if got := preview(strings.Repeat("ب", 50), 10); got != strings.Repeat("ب", 9)+"…" {
		t.Fatal(got)
	}
}

// The tray is an add-on: a bare device has no login entry and refuses to run it, and the switch
// writes and removes the entry.
func TestTrayFollowsItsAddOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	s, state := moduleStore(t)
	if err := s.BootstrapModules(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"run"}, {"autostart", "on"}} {
		if err := trayCommand(state, args); err == nil || !strings.Contains(err.Error(), "Tray icon") {
			t.Fatalf("a bare device accepted tray %v: %v", args, err)
		}
	}
	if err := os.Mkdir(filepath.Join(state, "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(state, "app", "covey")
	// The entry's Exec is this test binary; with an unknown role it exits at once instead of testing again.
	t.Setenv("COVEY_TEST_ROLE", "none")
	if err := os.WriteFile(app, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := moduleCommand(state, s, []string{"enable", "share"}); err != nil || trayAutostartEnabled() {
		t.Fatal("another add-on added the tray", err)
	}
	if err := moduleCommand(state, s, []string{"enable", "tray"}); err != nil {
		t.Fatal(err)
	}
	if entry, err := os.ReadFile(trayAutostartPath()); err != nil || !strings.Contains(string(entry), app) {
		t.Fatalf("no login entry for %s: %s %v", app, entry, err)
	}
	if err := moduleCommand(state, s, []string{"disable", "tray"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(trayAutostartPath()); !os.IsNotExist(err) {
		t.Fatal("the login entry stayed", err)
	}
	// An entry left by an earlier Covey goes at the next start of the app.
	if err := writeTrayAutostart("/old/covey-core", state, app); err != nil {
		t.Fatal(err)
	}
	if err := linuxIntegrateCommand(state, []string{"--app", app}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(trayAutostartPath()); !os.IsNotExist(err) {
		t.Fatal("linux-integrate kept the old login entry", err)
	}
}
