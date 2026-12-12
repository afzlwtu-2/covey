// Tests the netstats command's reset and its cached metered-network answer.
package main

import (
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"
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
