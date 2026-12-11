// Tests that limits are read once on the device that runs the agents and shared with every device that asks, that a waiting device hears of a new readout, and that a chat remembers the device that started it.
package agentchat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newMeterManager is a manager with one agent whose usage command counts its runs.
func newMeterManager(t *testing.T) (*Manager, string) {
	t.Helper()
	state := t.TempDir()
	count := filepath.Join(t.TempDir(), "count")
	exe, _ := os.Executable()
	prov := []Provider{{ID: "meter", Name: "Meter", Protocol: ProtoACP, Command: []string{exe},
		Usage: []string{"/bin/sh", "-c", "echo x >> " + count + "; sleep 0.2; echo '5-hour limit: 40% used'"}}}
	b, _ := json.Marshal(prov)
	if err := os.MkdirAll(filepath.Dir(CustomProvidersFile(state)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + home} }})
	m.NoKeeper = true
	return m, count
}

func reads(t *testing.T, count string) int {
	t.Helper()
	b, _ := os.ReadFile(count)
	return strings.Count(string(b), "x")
}

func askQuota(t *testing.T, m *Manager, peer, query string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, Prefix+"/quota?accounts=1"+query, nil)
	if peer != "" {
		req.Header.Set(PeerHeader, peer)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("quota %s: %d %s", query, rec.Code, rec.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestLimitsAreReadOnceAndShared(t *testing.T) {
	m, count := newMeterManager(t)
	// Three devices ask at once: one read answers them all.
	var wg sync.WaitGroup
	for _, peer := range []string{"", "phone", "tablet"} {
		wg.Add(1)
		go func() { defer wg.Done(); askQuota(t, m, peer, "") }()
	}
	wg.Wait()
	if n := reads(t, count); n != 1 {
		t.Fatalf("three devices at once read %d times", n)
	}
	// Another device's refresh gets the readout this device keeps.
	q := askQuota(t, m, "phone", "&refresh=1")
	if n := reads(t, count); n != 1 {
		t.Fatalf("a paired device's refresh read again (%d)", n)
	}
	list, _ := q["quotas"].([]any)
	if len(list) != 1 || !strings.Contains(string(mustJSON(list[0])), `"used_percent":40`) {
		t.Fatalf("shared readout: %s", mustJSON(q))
	}
	// This device's own refresh reads again once the readout is older than quotaFresh.
	old := quotaFresh
	quotaFresh = 0
	t.Cleanup(func() { quotaFresh = old })
	askQuota(t, m, "", "&refresh=1")
	if n := reads(t, count); n != 2 {
		t.Fatalf("own refresh: %d reads", n)
	}
}

func TestWaitingDeviceHearsOfANewReadout(t *testing.T) {
	m, count := newMeterManager(t)
	first := askQuota(t, m, "phone", "")
	seq := int64(first["seq"].(float64))
	got := make(chan map[string]any, 1)
	start := time.Now()
	go func() { got <- askQuota(t, m, "phone", "&wait=20&since="+jsonNum(seq)) }()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-got:
		t.Fatal("the wait answered before a new readout")
	default:
	}
	// The owner reads again (its background pass or its own refresh).
	m.accounts(0)
	select {
	case r := <-got:
		if int64(r["seq"].(float64)) <= seq {
			t.Fatalf("seq did not move: %v", r["seq"])
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("answered only at the timeout")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the waiting device was not told")
	}
	if n := reads(t, count); n != 2 {
		t.Fatalf("reads: %d", n)
	}
	// A stale seq (the owner restarted) answers at once.
	r := askQuota(t, m, "phone", "&wait=20&since=99999")
	if r["seq"] == nil {
		t.Fatalf("no seq: %v", r)
	}
}

func TestBackgroundReadsOnlyWhileSomeoneLooks(t *testing.T) {
	m, count := newMeterManager(t)
	oldEvery, oldInterest := QuotaEvery, quotaInterest
	QuotaEvery, quotaInterest = 150*time.Millisecond, time.Second
	t.Cleanup(func() { QuotaEvery, quotaInterest = oldEvery, oldInterest })
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { m.runQuotas(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	time.Sleep(500 * time.Millisecond)
	if n := reads(t, count); n != 0 {
		t.Fatalf("read %d times with nobody looking", n)
	}
	m.WantQuota()
	deadline := time.Now().Add(5 * time.Second)
	for reads(t, count) < 2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := reads(t, count); n < 2 {
		t.Fatalf("background reads while looked at: %d", n)
	}
	time.Sleep(1500 * time.Millisecond) // interest lapses
	n := reads(t, count)
	time.Sleep(600 * time.Millisecond)
	if reads(t, count) != n {
		t.Fatal("kept reading after everyone stopped looking")
	}
}

func TestChatRemembersTheDeviceThatStartedIt(t *testing.T) {
	m, _ := newTestManager(t)
	body := `{"provider":"fake-acp","cwd":"` + t.TempDir() + `"}`
	req := httptest.NewRequest(http.MethodPost, Prefix+"/sessions", strings.NewReader(body))
	req.Header.Set(PeerHeader, "phone-id")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	var info Info
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || info.Origin != "phone-id" || !info.Mine {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	overview := func(peer string) map[string]bool {
		req := httptest.NewRequest(http.MethodGet, Prefix, nil)
		if peer != "" {
			req.Header.Set(PeerHeader, peer)
		}
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, req)
		var o struct {
			Sessions []Info `json:"sessions"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &o)
		out := map[string]bool{}
		for _, s := range o.Sessions {
			out[s.ID] = s.Mine
		}
		return out
	}
	if mine := overview("phone-id"); !mine[info.ID] {
		t.Fatalf("the phone does not see its chat as its own: %v", mine)
	}
	if mine := overview("tablet-id"); mine[info.ID] {
		t.Fatal("another device sees the chat as its own")
	}
	if got, _ := m.Get(info.ID); got.Info().Origin != "phone-id" {
		t.Fatalf("origin lost: %+v", got.Info())
	}
}

func jsonNum(n int64) string { return string(mustJSON(n)) }

func TestAgyUsageNoiseIsDropped(t *testing.T) {
	out := "ERROR: logging before google.Init: I1211 11:25:38.774258       1 server_zerog.go:66] Initialized Android local timezone to Asia/Karachi\nError: Please sign in to view account usage. Launch the CLI without arguments to sign in."
	if got := agyNoise(out); got != "Error: Please sign in to view account usage. Launch the CLI without arguments to sign in." {
		t.Fatalf("%q", got)
	}
	if got := agyNoise("W1211 01:02:03.5 7 x.go:1] warm\n{\"a\":1}"); got != `{"a":1}` {
		t.Fatalf("%q", got)
	}
}
