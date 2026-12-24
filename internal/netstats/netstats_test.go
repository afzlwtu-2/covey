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
	actMu.Lock()
	acts = map[actKey]int{}
	groups = map[string][]Activity{}
	actMu.Unlock()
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
	if r := find(recs, Key{Service: ServiceCovey, Transport: TransportRelay, Link: "wlan0"}); r.Rx != 11 || r.Tx != 21 {
		t.Fatalf("covey = %+v", r)
	}
	if r := find(recs, Key{Service: ServiceFiles, Transport: TransportRelay, Link: "wlan0"}); r.Rx != 100 || r.Tx != 0 {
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
	if r := find(Records(), Key{Service: ServiceCovey, Transport: TransportLAN, Link: "eth0"}); r.Rx != 3 || r.Tx != 5 {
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
	Add(Key{Service: ServiceFiles, Transport: TransportLAN, Link: "wlan0"}, 1000, 10)
	Add(Key{Service: ServiceCovey, Transport: TransportTailnet, Link: "tsnet", Inner: true}, 50, 50)
	if err := Flush(state); err != nil {
		t.Fatal(err)
	}
	// A finished process from this boot, and one from the previous boot.
	dead := processFile{PID: 1 << 30, Start: "1", Boot: bootID(), Records: []Record{{Key: Key{Service: ServiceSSH, Transport: TransportRelay, Link: "wlan0"}, Rx: 7, Tx: 8}}}
	old := processFile{PID: 1<<30 + 1, Start: "1", Boot: "previous-boot", Records: []Record{{Key: Key{Service: ServiceSSH, Transport: TransportRelay, Link: "wlan0"}, Rx: 999, Tx: 999}}}
	_ = writeJSON(filepath.Join(Dir(state), "p-dead.json"), dead)
	_ = writeJSON(filepath.Join(Dir(state), "p-old.json"), old)
	snap, err := Read(state)
	if err != nil {
		t.Fatal(err)
	}
	if r := find(snap.Records, Key{Service: ServiceSSH, Transport: TransportRelay, Link: "wlan0"}); r.Rx != 7 || r.Tx != 8 {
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
	if r := find(snap.Records, Key{Service: ServiceSSH, Transport: TransportRelay, Link: "wlan0"}); r.Rx != 7 {
		t.Fatalf("folded totals lost: %+v", r)
	}
}

func TestReadDropsTotalsFromAnotherBoot(t *testing.T) {
	reset()
	state := t.TempDir()
	_ = os.MkdirAll(Dir(state), 0o700)
	_ = writeJSON(filepath.Join(Dir(state), "totals.json"), totalsFile{Boot: "previous-boot", Since: 1, Created: 1,
		Records: []Record{{Key: Key{Service: ServiceFiles, Transport: TransportLAN, Link: "wlan0"}, Rx: 5, Tx: 5}}})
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
	Add(Key{Service: ServiceFiles, Transport: TransportLAN, Link: "wlan0"}, 1000, 100)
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
	realBoot := bootTime
	bootTime = func() time.Time { return time.UnixMilli(now).Add(-time.Hour) } // this computer may have just booted
	defer func() { bootTime = realBoot }()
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

func TestIdleUIDBytesAreNotTheTerminals(t *testing.T) {
	state := t.TempDir()
	_ = os.MkdirAll(Dir(state), 0o700)
	boot := bootTime().UnixMilli()
	_ = writeJSON(filepath.Join(Dir(state), "totals.json"), totalsFile{Boot: bootID(), Since: boot, Created: boot + 60_000})
	busy := false
	TerminalBusy = func() bool { return busy }
	t.Cleanup(func() { TerminalBusy = func() bool { return true } })
	terminal := func(uid [2]int64) [2]int64 {
		t.Helper()
		snap, err := ReadUID(state, &uid)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range snap.Records {
			if r.Service == ServiceTerminal {
				return [2]int64{r.Rx, r.Tx}
			}
		}
		return [2]int64{}
	}
	busy = true
	if got := terminal([2]int64{1000, 500}); got != [2]int64{1000, 500} {
		t.Fatalf("busy terminal = %v", got)
	}
	// Nothing in the terminal: protocol overhead and other app bytes stay out of it.
	busy = false
	if got := terminal([2]int64{1600, 900}); got != [2]int64{1000, 500} {
		t.Fatalf("idle growth counted: %v", got)
	}
	// A download the agent saw between two reads still counts.
	MarkTerminalBusy(state)
	if got := terminal([2]int64{2600, 1000}); got != [2]int64{2000, 600} {
		t.Fatalf("download between reads = %v", got)
	}
	_ = os.Remove(filepath.Join(Dir(state), busyFile))
	if got := terminal([2]int64{2700, 1100}); got != [2]int64{2000, 600} {
		t.Fatalf("idle after the download = %v", got)
	}
	// The agent settles the app's own download (idle) the moment a terminal program starts,
	// then the program's bytes (busy) when it ends, without a read in between.
	CloseTerminalInterval(state, [2]int64{7700, 1200}, false)
	MarkTerminalBusy(state)
	CloseTerminalInterval(state, [2]int64{8700, 1300}, true)
	_ = os.Remove(filepath.Join(Dir(state), busyFile))
	if got := terminal([2]int64{8700, 1300}); got != [2]int64{3000, 700} {
		t.Fatalf("settled intervals = %v", got)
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

func TestActivitiesReachTheSnapshot(t *testing.T) {
	reset()
	state := t.TempDir()
	if end := Begin(ServiceCovey, DirectionIn, "x"); len(Activities()) != 0 {
		t.Fatal("Covey control traffic counted as an activity")
	} else {
		end()
	}
	endA := Begin(ServiceSSH, DirectionIn, "peer-a")
	endB := Begin(ServiceSSH, DirectionIn, "peer-a")
	endC := Begin(ServiceFiles, DirectionOut, "peer-b")
	SetActive("sampler", []Activity{{Service: ServiceTerminal, Direction: DirectionOut, Count: 2}})
	if err := Flush(state); err != nil {
		t.Fatal(err)
	}
	snap, err := Read(state)
	if err != nil {
		t.Fatal(err)
	}
	want := []Activity{
		{ServiceFiles, DirectionOut, "peer-b", 1},
		{ServiceSSH, DirectionIn, "peer-a", 2},
		{ServiceTerminal, DirectionOut, "", 2},
	}
	if len(snap.Active) != len(want) {
		t.Fatalf("active = %+v", snap.Active)
	}
	for i := range want {
		if snap.Active[i] != want[i] {
			t.Fatalf("active = %+v", snap.Active)
		}
	}
	endA()
	endA() // ending twice counts once
	endB()
	endC()
	SetActive("sampler", nil)
	_ = Flush(state)
	if snap, _ = Read(state); len(snap.Active) != 0 {
		t.Fatalf("ended activities still shown: %+v", snap.Active)
	}
	// Activities of a process that is gone are not shown.
	dead := processFile{PID: 1 << 30, Start: "1", Boot: bootID(), Active: []Activity{{ServiceSSH, DirectionOut, "p", 1}}}
	_ = writeJSON(filepath.Join(Dir(state), "p-gone.json"), dead)
	if snap, _ = Read(state); len(snap.Active) != 0 {
		t.Fatalf("a finished process's activity is shown: %+v", snap.Active)
	}
}

func TestWindows(t *testing.T) {
	k := Key{Service: ServiceFiles, Transport: TransportLAN, Link: "wlan0"}
	rec := func(rx int64) []Record { return []Record{{Key: k, Rx: rx, Tx: rx / 10}} }
	now := time.Now()
	h := func(hours float64) int64 { return now.Add(-time.Duration(hours * float64(time.Hour))).UnixMilli() }
	bootOld := h(24 * 10)
	samples := []historySample{
		{At: h(30), Boot: "b1", Since: bootOld, Records: rec(1000)},
		{At: h(25), Boot: "b1", Since: bootOld, Records: rec(5000)},
		{At: h(23), Boot: "b1", Since: bootOld, Records: rec(6000)},
		// A reboot 10 hours ago: counts restart.
		{At: h(9), Boot: "b2", Since: h(10), Records: rec(300)},
	}
	day := window(samples, "b2", h(10), h(10), 0, rec(800), now, 24*time.Hour)
	// b1: 6000 - 5000 (the sample before the day began); b2: everything since boot.
	if len(day.Records) != 1 || day.Records[0].Rx != 1000+800 {
		t.Fatalf("day = %+v", day)
	}
	week := window(samples, "b2", h(10), h(10), 0, rec(800), now, 7*24*time.Hour)
	// The week started before the first sample of b1: from that sample on.
	if week.Records[0].Rx != 5000+800 || week.Since != h(30) {
		t.Fatalf("week = %+v (since %d, want %d)", week, week.Since, h(30))
	}
	// Counting started an hour ago, after an update, with no samples yet.
	fresh := window(nil, "b3", h(100), h(1), 0, rec(50), now, 24*time.Hour)
	if fresh.Records[0].Rx != 50 || fresh.Since != h(1) {
		t.Fatalf("fresh = %+v", fresh)
	}
}

func TestHistorySamplesHourly(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	k := []Record{{Key: Key{Service: ServiceSSH}, Rx: 1}}
	if s := sampleHistory(dir, "b", 1, k, now, false); len(s.Samples) != 0 {
		t.Fatal("sampled without the terminal's share")
	}
	sampleHistory(dir, "b", 1, k, now, true)
	if s := sampleHistory(dir, "b", 1, k, now.Add(10*time.Minute), true).Samples; len(s) != 1 {
		t.Fatalf("sampled again within the hour: %d", len(s))
	}
	if s := sampleHistory(dir, "b", 1, k, now.Add(time.Hour), true).Samples; len(s) != 2 {
		t.Fatalf("no hourly sample: %d", len(s))
	}
	if s := sampleHistory(dir, "b", 1, k, now.Add(9*24*time.Hour), true).Samples; len(s) != 1 {
		t.Fatalf("old samples kept: %d", len(s))
	}
}

func TestResetZeroesWindowsAndKeepsBootCounts(t *testing.T) {
	reset()
	state := t.TempDir()
	k := Key{Service: ServiceCovey, Transport: TransportRelay, Link: "wlan0"}
	Add(k, 1000, 100)
	_ = Flush(state)
	uid := &[2]int64{1000, 100} // the UID moved only what Covey carried: no terminal share
	snap, err := ReadUID(state, uid)
	if err != nil {
		t.Fatal(err)
	}
	if r := find(snap.Windows["day"].Records, k); r.Rx != 1000 || snap.Reset != 0 {
		t.Fatalf("before reset: day %+v, reset %d", r, snap.Reset)
	}
	before := time.Now().UnixMilli()
	snap, err = ResetTotals(state, uid)
	if err != nil {
		t.Fatal(err)
	}
	for name, w := range snap.Windows {
		if len(w.Records) != 0 || w.Since < before {
			t.Fatalf("%s after reset = %+v (since %d, reset at or after %d)", name, w, w.Since, before)
		}
	}
	// The counts since boot, which the live rates come from, are kept.
	if r := find(snap.Records, k); r.Rx != 1000 || snap.Reset < before {
		t.Fatalf("boot counts lost: %+v, reset %d", r, snap.Reset)
	}
	// New bytes count from the reset, and the reset survives a fresh read (another process).
	time.Sleep(5 * time.Millisecond) // reads are seconds apart; not within the reset's millisecond
	Add(k, 50, 5)
	_ = Flush(state)
	uid = &[2]int64{1050, 105}
	snap, err = ReadUID(state, uid)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"day", "week"} {
		if r := find(snap.Windows[name].Records, k); r.Rx != 50 || r.Tx != 5 {
			t.Fatalf("%s after reset = %+v, want 50/5", name, r)
		}
	}
	if snap.Reset < before {
		t.Fatalf("reset not kept: %d", snap.Reset)
	}
}

func TestWindowStartsAtReset(t *testing.T) {
	k := Key{Service: ServiceFiles, Transport: TransportLAN, Link: "wlan0"}
	rec := func(rx int64) []Record { return []Record{{Key: k, Rx: rx}} }
	now := time.Now()
	h := func(hours float64) int64 { return now.Add(-time.Duration(hours * float64(time.Hour))).UnixMilli() }
	samples := []historySample{
		{At: h(30), Boot: "b1", Since: h(100), Records: rec(1000)},
		{At: h(20), Boot: "b1", Since: h(100), Records: rec(4000)},
		// Reset in the previous boot, 15 hours ago: its sample holds the counts then.
		{At: h(15), Boot: "b1", Since: h(100), Records: rec(4500)},
		{At: h(12), Boot: "b1", Since: h(100), Records: rec(4700)},
		{At: h(9), Boot: "b2", Since: h(10), Records: rec(300)},
	}
	day := window(samples, "b2", h(10), h(10), h(15), rec(800), now, 24*time.Hour)
	if r := find(day.Records, k); r.Rx != 200+800 || day.Since != h(15) {
		t.Fatalf("day = %+v (since %d, want %d)", day, day.Since, h(15))
	}
}
