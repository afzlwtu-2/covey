package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"covey/internal/agents"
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

// An alert reaches paired devices only when an agent the Agents tab started or opened, and has
// not muted, is behind it.
func TestOnlyOpenedUnmutedAgentsAlert(t *testing.T) {
	dir := t.TempDir()
	reg := agents.OpenRegistry(dir)
	nt := &notifier{reg: reg}
	if nt.agentAllowed("") || nt.agentAllowed("t3:thread-9") {
		t.Fatal("an agent nobody opened may alert")
	}
	reg.Track("t3:thread-9")
	if !nt.agentAllowed("t3:thread-9") {
		t.Fatal("an opened agent may not alert")
	}
	reg.SetMuted("t3:thread-9", true)
	if nt.agentAllowed("t3:thread-9") {
		t.Fatal("a muted agent may alert")
	}
	if (&notifier{}).agentAllowed("t3:thread-9") {
		t.Fatal("alerts allowed without an agent list")
	}
}

// The T3 watcher names the thread behind each alert, so the gate can find it.
func TestT3AlertsNameTheirThread(t *testing.T) {
	tr := &t3Tracker{}
	tr.apply(json.RawMessage(`{"kind":"snapshot","snapshot":{"threads":[{"id":"th-1","status":"running","providerInstanceId":"codex"}]}}`))
	out := tr.apply(json.RawMessage(`{"kind":"thread.updated","thread":{"id":"th-1","status":"completed","providerInstanceId":"codex","title":"Fix it"}}`))
	if len(out) != 1 || out[0].Agent != "t3:th-1" {
		t.Fatalf("alerts %+v", out)
	}
}
