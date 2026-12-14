// Tests the netstats command's reset and its cached metered-network answer.
package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	netprocess "covey/internal/netgw/process"
	"covey/internal/netstats"
	"covey/internal/storage"
)

func TestCachedMeteredAsksOncePerWindow(t *testing.T) {
	state := t.TempDir()
	calls := 0
	old := meteredNow
	meteredNow = func(string) (bool, string) { calls++; return calls == 1, "metered network" }
	defer func() { meteredNow = old }()
	now := time.Now()
	if m, why := cachedMetered(state, now); !m || why != "metered network" {
		t.Fatalf("first = %v %q", m, why)
	}
	if m, _ := cachedMetered(state, now.Add(10*time.Second)); !m || calls != 1 {
		t.Fatalf("asked again within the window: metered %v, %d calls", m, calls)
	}
	if m, _ := cachedMetered(state, now.Add(meteredFresh+time.Second)); m || calls != 2 {
		t.Fatalf("stale answer kept: metered %v, %d calls", m, calls)
	}
}

func TestNetstatsResetCommand(t *testing.T) {
	state := t.TempDir()
	old := meteredNow
	meteredNow = func(string) (bool, string) { return true, "metered network" }
	defer func() { meteredNow = old }()
	if err := netstatsCommand(state, []string{"reset", "x"}); err == nil {
		t.Fatal("a bad argument was accepted")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	before := time.Now().UnixMilli()
	err = netstatsCommand(state, []string{"reset"})
	os.Stdout = stdout
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	var snap struct {
		Reset   int64  `json:"reset"`
		Metered bool   `json:"metered"`
		Network string `json:"network"`
		Windows map[string]struct {
			Since int64 `json:"since"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if snap.Reset < before || !snap.Metered || snap.Network != "metered network" || snap.Windows["day"].Since < before {
		t.Fatalf("reset output = %s", b)
	}
}

func TestNetstatsGatewaySummary(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := netprocess.SaveProcessPolicy(state, netprocess.ProcessPolicy{
		Version: 1,
		Linux:   "observe",
		Android: "root",
		Proxy:   true,
		Deny:    []string{"203.0.113.0/24"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "network-proxy-v1"), []byte("http://covey:tok@127.0.0.1:41234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOutboundBlocked(context.Background(), "peer-1", "files", true); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	var snap netstats.Snapshot
	enrichGatewaySnapshot(state, &snap, false)
	if snap.Gateway == nil {
		t.Fatal("expected gateway summary")
	}
	if !snap.Gateway.Active || !snap.Gateway.Proxy || snap.Gateway.DenyCount != 1 || snap.Gateway.PeerRules != 1 {
		t.Fatalf("unexpected gateway summary: %+v", snap.Gateway)
	}
	if !snap.TerminalMeasured {
		t.Fatal("expected TerminalMeasured=true when process proxy is active")
	}
}
