//go:build linux && !android

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The launcher entry is written once and left alone while it is current.
func TestLinuxIntegrateWritesLauncher(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	fake := filepath.Join(root, "fakebin")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "update-desktop-database"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake+":"+os.Getenv("PATH"))
	other := filepath.Join(data, "applications", "other.desktop")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("[Desktop Entry]\nExec=/usr/bin/other\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := filepath.Join(root, "bundle", "covey")
	if changed, err := writeLauncher(desktopQuote(app)); err != nil || !changed {
		t.Fatalf("launcher: %v %v", changed, err)
	}
	entry, _ := os.ReadFile(filepath.Join(data, "applications", "covey.desktop"))
	if !strings.Contains(string(entry), "Exec=\""+app+"\"\n") || !strings.Contains(string(entry), "Icon=covey\n") {
		t.Fatalf("launcher entry:\n%s", entry)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("an unrelated launcher was touched")
	}
	if changed, err := writeLauncher(desktopQuote(app)); err != nil || changed {
		t.Fatalf("second run should change nothing: %v %v", changed, err)
	}
}
