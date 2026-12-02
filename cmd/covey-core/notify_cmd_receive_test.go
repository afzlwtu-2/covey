package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Being paired never turns alerts on: a device shows them once it has set up agents in its
// own Agents tab, or when the user says so.
func TestAlertsFollowAgentSetup(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "agents"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agents", "settings.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var unset notifySettings
	if unset.receives(dir) {
		t.Fatal("alerts on with no agents set up")
	}
	write(`{"enabled":true,"providers":{"claude":false}}`)
	if unset.receives(dir) {
		t.Fatal("alerts on with every agent off")
	}
	write(`{"enabled":false,"providers":{"claude":true}}`)
	if unset.receives(dir) {
		t.Fatal("alerts on with agents switched off")
	}
	write(`{"enabled":true,"providers":{"claude":true}}`)
	if !unset.receives(dir) {
		t.Fatal("alerts off although an agent is set up")
	}
	off, on := false, true
	if (notifySettings{Receive: &off}).receives(dir) {
		t.Fatal("explicit off was ignored")
	}
	if err := os.Remove(filepath.Join(dir, "agents", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if !(notifySettings{Receive: &on}).receives(dir) {
		t.Fatal("explicit on was ignored")
	}
}
