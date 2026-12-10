// Tests Covey's own traffic counters: per-request services, process files and boot totals.
package netstats

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func reset() {
	mu.Lock()
	counters = map[Key]*counter{}
	mu.Unlock()
	dirty.Store(false)
	defaultService.Store("")
}

func find(recs []Record, k Key) Record {
	for _, r := range recs {
		if r.Key == k {
			return r
		}
	}
	return Record{Key: k}
}

func TestMeterSwitchesService(t *testing.T) {
	reset()
	m := NewMeter(Key{Transport: TransportRelay, Link: "wlan0"})
	m.Add(10, 20)
	m.SetService(ServiceFiles)
	m.Add(100, 0)
	m.SetService(ServiceCovey)
	m.Add(1, 1)
	recs := Records()
	if r := find(recs, Key{ServiceCovey, TransportRelay, "wlan0", false}); r.Rx != 11 || r.Tx != 21 {
		t.Fatalf("covey = %+v", r)
	}
	if r := find(recs, Key{ServiceFiles, TransportRelay, "wlan0", false}); r.Rx != 100 || r.Tx != 0 {
		t.Fatalf("files = %+v", r)
	}
	SetDefaultService(ServiceSSH)
	if NewMeter(Key{}).Service() != ServiceSSH {
		t.Fatal("process default service not applied")
	}
}

func TestWrapCountsAndSkipsLoopback(t *testing.T) {
	reset()
	a, b := net.Pipe()
	defer b.Close()
	if Wrap(a, Key{Transport: TransportLAN, Link: LinkLoopback}) != a {
		t.Fatal("loopback connection was metered")
	}
	w := Wrap(a, Key{Transport: TransportLAN, Link: "eth0"})
	if MeterOf(w) == nil || Unwrap(w) != a {
		t.Fatal("meter not reachable")
	}
	go func() { buf := make([]byte, 5); _, _ = b.Read(buf); _, _ = b.Write([]byte("abc")) }()
	_, _ = w.Write([]byte("hello"))
	buf := make([]byte, 3)
	_, _ = w.Read(buf)
	if r := find(Records(), Key{ServiceCovey, TransportLAN, "eth0", false}); r.Rx != 3 || r.Tx != 5 {
		t.Fatalf("got %+v", r)
	}
}

func TestServiceForPath(t *testing.T) {
	for path, want := range map[string]string{
		"/v1/ssh":            ServiceSSH,
		"/v1/desktop":        ServiceDesktop,
		"/v1/files/read":     ServiceFiles,
		"/v1/share/file":     ServiceFiles,
		"/v1/sync/blocks":    ServiceFiles,
		"/v1/update/package": ServiceFiles,
		"/v1/speedtest":      ServiceFiles,
		"/v1/status":         ServiceCovey,
		"/v1/ring":           ServiceCovey,
		"/v1/share/text":     ServiceCovey,
	} {
		if got := ServiceForPath(path); got != want {
			t.Errorf("%s = %s, want %s", path, got, want)
		}
	}
}

func TestReadFoldsFinishedProcesses(t *testing.T) {
	reset()
	state := t.TempDir()
	Add(Key{ServiceFiles, TransportLAN, "wlan0", false}, 1000, 10)
	Add(Key{ServiceCovey, TransportTailnet, "tsnet", true}, 50, 50)
	if err := Flush(state); err != nil {
		t.Fatal(err)
	}
	// A finished process from this boot, and one from the previous boot.
	dead := processFile{PID: 1 << 30, Start: "1", Boot: bootID(), Records: []Record{{Key: Key{ServiceSSH, TransportRelay, "wlan0", false}, Rx: 7, Tx: 8}}}
	old := processFile{PID: 1<<30 + 1, Start: "1", Boot: "previous-boot", Records: []Record{{Key: Key{ServiceSSH, TransportRelay, "wlan0", false}, Rx: 999, Tx: 999}}}
	_ = writeJSON(filepath.Join(Dir(state), "p-dead.json"), dead)
	_ = writeJSON(filepath.Join(Dir(state), "p-old.json"), old)
	snap, err := Read(state)
	if err != nil {
		t.Fatal(err)
	}
	if r := find(snap.Records, Key{ServiceSSH, TransportRelay, "wlan0", false}); r.Rx != 7 || r.Tx != 8 {
		t.Fatalf("ssh = %+v", r)
	}
	if snap.WireRx != 1007 || snap.WireTx != 18 {
		t.Fatalf("wire = %d/%d (inner bytes must not count)", snap.WireRx, snap.WireTx)
	}
	for _, name := range []string{"p-dead.json", "p-old.json"} {
		if _, err := os.Stat(filepath.Join(Dir(state), name)); !os.IsNotExist(err) {
			t.Fatalf("%s was not folded or dropped", name)
		}
	}
	// The dead process stays counted through totals.json.
	snap, _ = Read(state)
	if r := find(snap.Records, Key{ServiceSSH, TransportRelay, "wlan0", false}); r.Rx != 7 {
		t.Fatalf("folded totals lost: %+v", r)
	}
}

func TestReadDropsTotalsFromAnotherBoot(t *testing.T) {
	reset()
	state := t.TempDir()
	_ = os.MkdirAll(Dir(state), 0o700)
	_ = writeJSON(filepath.Join(Dir(state), "totals.json"), totalsFile{Boot: "previous-boot", Since: 1, Created: 1,
		Records: []Record{{Key: Key{ServiceFiles, TransportLAN, "wlan0", false}, Rx: 5, Tx: 5}}})
	snap, err := Read(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Records) != 0 || snap.Since <= 1 {
		t.Fatalf("old boot kept: %+v", snap)
	}
}

func TestTerminalIsUIDBytesCoveyDidNotCarry(t *testing.T) {
	reset()
	state := t.TempDir()
	Add(Key{ServiceFiles, TransportLAN, "wlan0", false}, 1000, 100)
	_ = Flush(state)
	boot := bootTime().UnixMilli()
	_ = writeJSON(filepath.Join(Dir(state), "totals.json"), totalsFile{Boot: bootID(), Since: boot, Created: boot + 60_000})
	// Counting started at boot: everything else the UID moved is the terminal's.
	snap, err := ReadUID(state, &[2]int64{1500, 400})
	if err != nil {
		t.Fatal(err)
	}
	term := Record{}
	for _, r := range snap.Records {
		if r.Service == ServiceTerminal {
			term = r
		}
	}
	if term.Rx != 500 || term.Tx != 300 {
		t.Fatalf("terminal = %+v", term)
	}

	// Counting that started long after boot (an update) leaves earlier bytes out.
	reset()
	state = t.TempDir()
	_ = os.MkdirAll(Dir(state), 0o700)
	now := time.Now().UnixMilli()
	_ = writeJSON(filepath.Join(Dir(state), "totals.json"), totalsFile{Boot: bootID(), Since: now - int64(time.Hour/time.Millisecond), Created: now})
	if snap, _ = ReadUID(state, &[2]int64{9000, 9000}); len(snap.Records) != 0 {
		t.Fatalf("bytes from before counting were counted: %+v", snap.Records)
	}
	snap, _ = ReadUID(state, &[2]int64{9100, 9050})
	if len(snap.Records) != 1 || snap.Records[0].Rx != 100 || snap.Records[0].Tx != 50 {
		t.Fatalf("terminal after update = %+v", snap.Records)
	}
	b, _ := os.ReadFile(filepath.Join(Dir(state), "totals.json"))
	var tf totalsFile
	if json.Unmarshal(b, &tf) != nil || tf.UIDBase == nil || tf.UIDBase[0] != 9000 {
		t.Fatalf("base not kept: %s", b)
	}
}

func TestFallbackLinksFindsLoopback(t *testing.T) {
	links := fallbackLinks()
	if links == nil {
		t.Skip("no fallback on this platform")
	}
	t.Log(links)
	if name := links[netip.MustParseAddr("127.0.0.1")]; name != "lo" {
		t.Fatalf("127.0.0.1 = %q in %v", name, links)
	}
}
