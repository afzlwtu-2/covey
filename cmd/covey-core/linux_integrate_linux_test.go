//go:build linux && !android

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A pre-rename install moves to covey.desktop and covey-agent.service.
func TestLinuxIntegrateMigratesLegacyInstall(t *testing.T) {
	root := t.TempDir()
	data, config, state := filepath.Join(root, "data"), filepath.Join(root, "config"), filepath.Join(root, "state")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_CONFIG_HOME", config)
	fake := filepath.Join(root, "fakebin")
	log := filepath.Join(root, "systemctl.log")
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	// is-active and is-enabled succeed: the old service ran at login.
	write(filepath.Join(fake, "systemctl"), "#!/bin/sh\necho \"$*\" >> "+log+"\n", 0o755)
	t.Setenv("PATH", fake+":"+os.Getenv("PATH"))

	app := filepath.Join(root, "bundle", "covey")
	write(filepath.Join(data, "applications", "devicebridge.desktop"), "[Desktop Entry]\nExec="+filepath.Join(root, "bundle", "devicebridge")+"\n", 0o644)
	write(filepath.Join(data, "icons", "hicolor", "512x512", "apps", "devicebridge.png"), "old", 0o644)
	other := filepath.Join(data, "applications", "other.desktop")
	write(other, "[Desktop Entry]\nExec=/usr/bin/other\n", 0o644)
	units := filepath.Join(config, "systemd", "user")
	write(filepath.Join(units, "devicebridge-agent.service"), "[Service]\nExecStart="+filepath.Join(state, "bin", "bridge-agent")+" --state "+state+" --interface wlan0 --port 8731\n", 0o644)
	write(filepath.Join(state, "bin", "bridge-agent"), "old agent", 0o755)
	write(filepath.Join(state, "bin", "bridge-cli"), "old cli", 0o755)

	if changed, err := writeLauncher(app); err != nil || !changed {
		t.Fatalf("launcher: %v %v", changed, err)
	}
	entry, _ := os.ReadFile(filepath.Join(data, "applications", "covey.desktop"))
	if !strings.Contains(string(entry), "Exec=\""+app+"\"\n") || !strings.Contains(string(entry), "Icon=covey\n") {
		t.Fatalf("launcher entry:\n%s", entry)
	}
	for _, gone := range []string{"applications/devicebridge.desktop", "icons/hicolor/512x512/apps/devicebridge.png"} {
		if _, err := os.Stat(filepath.Join(data, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed: %v", gone, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("an unrelated launcher was touched")
	}
	if changed, err := writeLauncher(app); err != nil || changed {
		t.Fatalf("second run should change nothing: %v %v", changed, err)
	}

	self, _ := os.Executable()
	if migrated, err := migrateAgentService(state, self); err != nil || !migrated {
		t.Fatalf("service: %v %v", migrated, err)
	}
	unit, _ := os.ReadFile(filepath.Join(units, "covey-agent.service"))
	want := "ExecStart=" + filepath.Join(state, "bin", "covey-core") + " agent --state " + state + " --interface wlan0 --port 8731\n"
	if !strings.Contains(string(unit), want) {
		t.Fatalf("unit:\n%s", unit)
	}
	for _, gone := range []string{filepath.Join(units, "devicebridge-agent.service"), filepath.Join(state, "bin", "bridge-agent"), filepath.Join(state, "bin", "bridge-cli")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed: %v", gone, err)
		}
	}
	if info, err := os.Stat(filepath.Join(state, "bin", "covey-core")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("covey-core not installed: %v", err)
	}
	calls, _ := os.ReadFile(log)
	for _, call := range []string{"--user disable --now devicebridge-agent.service", "--user enable covey-agent.service", "--user restart covey-agent.service"} {
		if !strings.Contains(string(calls), call+"\n") {
			t.Fatalf("missing systemctl %q in:\n%s", call, calls)
		}
	}
	if migrated, err := migrateAgentService(state, self); err != nil || migrated {
		t.Fatalf("second migration should do nothing: %v %v", migrated, err)
	}
}

// A unit that runs a different installation is not touched.
func TestLinuxIntegrateLeavesForeignUnit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	unit := filepath.Join(root, "systemd", "user", "devicebridge-agent.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Service]\nExecStart=/opt/other/bridge-agent --state /opt/other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	if migrated, err := migrateAgentService(filepath.Join(root, "state"), self); err != nil || migrated {
		t.Fatalf("foreign unit migrated: %v %v", migrated, err)
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatal("foreign unit removed")
	}
}

func TestRenameLegacySidecars(t *testing.T) {
	state := t.TempDir()
	bin := filepath.Join(state, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"bridge-sync": "old sync", "bridge-wg": "old wg", "covey-wg": "new wg"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	renamed, err := renameLegacySidecars(state)
	if err != nil || len(renamed) != 1 || renamed[0] != "covey-sync" {
		t.Fatalf("renamed %v %v", renamed, err)
	}
	if data, _ := os.ReadFile(filepath.Join(bin, "covey-sync")); string(data) != "old sync" {
		t.Fatalf("covey-sync %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(bin, "covey-wg")); string(data) != "new wg" {
		t.Fatalf("an existing covey-wg was replaced: %q", data)
	}
	for _, gone := range []string{"bridge-sync", "bridge-wg"} {
		if _, err := os.Stat(filepath.Join(bin, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s left behind", gone)
		}
	}
}
