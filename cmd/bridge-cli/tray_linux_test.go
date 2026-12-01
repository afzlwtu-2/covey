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
	path := filepath.Join(t.TempDir(), "bridge-cli")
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
			name:       "lan with approved network",
			network:    `{"interface":"wlan0","cidr":"192.168.1.23/24"}`,
			connection: `{"transport":"lan","fallback_approved":true}`,
			want:       []string{"--interface", "wlan0", "--lan-cidr", "192.168.1.23/24", "--allow-route-fallback"},
		},
		{
			name:       "hotspot link",
			network:    `{"interface":"wlan0","cidr":"192.168.49.161/24","kind":"hotspot"}`,
			connection: `{"transport":"lan","active_link":"hotspot","endpoint":"192.168.49.1:8731"}`,
			want:       []string{"--manual-lan-context", "--interface", "wlan0", "--lan-cidr", "192.168.49.161/24", "--endpoint", "192.168.49.1:8731"},
		},
		{
			name:       "tailnet with remote approval",
			network:    `{"interface":"wlan0","cidr":"10.0.0.2/24"}`,
			connection: `{"transport":"tailnet","tailnet_endpoint":"100.64.0.9:8731","remote_approved":true}`,
			want:       []string{"--interface", "wlan0", "--lan-cidr", "10.0.0.2/24", "--transport", "tailnet", "--endpoint", "100.64.0.9:8731", "--approve-remote"},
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
	if err := writeTrayAutostart("/opt/co vey/bridge-cli", "/home/u/.local/share/devicebridge", "/opt/co vey/devicebridge"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trayAutostartPath())
	if err != nil {
		t.Fatal(err)
	}
	want := `Exec="/opt/co vey/bridge-cli" --state "/home/u/.local/share/devicebridge" tray --app "/opt/co vey/devicebridge"`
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
	if err := trayCommand(t.TempDir(), []string{"autostart", "on", "--app", "/opt/covey/devicebridge"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trayAutostartPath())
	if err != nil || !strings.Contains(string(data), `--app "/opt/covey/devicebridge"`) {
		t.Fatalf("%s %v", data, err)
	}
	if err := trayCommand(t.TempDir(), []string{"--app", "/x", "autostart", "off"}); err != nil {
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
