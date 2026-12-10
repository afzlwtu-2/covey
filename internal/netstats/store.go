// Keeps each Covey process's byte counts in STATE/netstats and adds them up since the device started.
package netstats

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Dir is where processes leave their counts.
func Dir(state string) string { return filepath.Join(state, "netstats") }

type processFile struct {
	PID     int        `json:"pid"`
	Start   string     `json:"start,omitempty"` // /proc/PID/stat start time, to tell a reused PID apart
	Boot    string     `json:"boot,omitempty"`
	Updated int64      `json:"updated"` // Unix milliseconds
	Records []Record   `json:"records"`
	Active  []Activity `json:"active,omitempty"`
}

type totalsFile struct {
	Boot    string   `json:"boot,omitempty"`
	Since   int64    `json:"since"`   // Unix milliseconds: when this device started
	Created int64    `json:"created"` // Unix milliseconds: when counting started this boot
	Records []Record `json:"records"`
	// UIDBase is the app's own bytes (UID total minus Covey's wire bytes) that came before
	// counting started, when it started well after boot (an update or the first install).
	UIDBase *[2]int64 `json:"uid_base,omitempty"`
}

// countingLate is how long after boot counting may start and still count as from boot.
const countingLate = 5 * time.Minute

var flushMu sync.Mutex

// Flush writes this process's counts under state when they changed. Call it on a timer the
// process already has, and before it exits.
func Flush(state string) error {
	if state == "" || !dirty.Load() {
		return nil
	}
	flushMu.Lock()
	defer flushMu.Unlock()
	if !dirty.Swap(false) {
		return nil
	}
	pid := os.Getpid()
	f := processFile{PID: pid, Start: procStart(pid), Boot: bootID(), Updated: time.Now().UnixMilli(), Records: Records(), Active: Activities()}
	if err := os.MkdirAll(Dir(state), 0o700); err != nil {
		dirty.Store(true)
		return err
	}
	name := fmt.Sprintf("p-%d-%s.json", pid, f.Start)
	if err := writeJSON(filepath.Join(Dir(state), name), f); err != nil {
		dirty.Store(true)
		return err
	}
	return nil
}

// Snapshot is everything Covey counted on this device since it started.
type Snapshot struct {
	Since   int64    `json:"since"`   // Unix milliseconds
	Counted int64    `json:"counted"` // Unix milliseconds: when counting started this boot
	Records []Record `json:"records"` // merged by key
	// Windows has the traffic of the last day and week ("day", "week").
	Windows map[string]Window `json:"windows"`
	// Active is what running Covey processes are doing now (SSH, files, desktop, terminal).
	Active []Activity `json:"active"`
	// WireRx and WireTx add up the bytes that crossed a network link (inner bytes left out).
	WireRx int64 `json:"wire_rx"`
	WireTx int64 `json:"wire_tx"`
}

// Read adds up the counts of running and finished Covey processes. Finished processes are
// folded into the totals; totals from before the last boot are dropped.
func Read(state string) (Snapshot, error) { return ReadUID(state, nil) }

// TransportInternet is the terminal's own connections, which go straight to the internet.
const TransportInternet = "internet"

// ReadUID is Read plus, where the platform reports the app UID's bytes since boot (Android),
// a Terminal record: the UID's bytes that Covey did not carry itself. On Android the terminal
// shares the app's UID, so that is what its programs sent and received.
func ReadUID(state string, uid *[2]int64) (Snapshot, error) {
	dir := Dir(state)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Snapshot{}, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return Snapshot{}, err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return Snapshot{}, err
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)

	boot := bootID()
	var totals totalsFile
	_ = readJSON(filepath.Join(dir, "totals.json"), &totals)
	changed := false
	if totals.Boot != boot || totals.Since == 0 {
		totals = totalsFile{Boot: boot, Since: bootTime().UnixMilli(), Created: time.Now().UnixMilli()}
		changed = true
	}
	// Older totals took the start time from /proc/uptime, which Android apps cannot read.
	if boot := bootTime().UnixMilli(); totals.Since-boot > 60_000 || boot-totals.Since > 60_000 {
		totals.Since = boot
		changed = true
	}
	if totals.Created == 0 {
		totals.Created = time.Now().UnixMilli()
		changed = true
	}
	sum := map[Key]*Record{}
	add := func(r Record) {
		if s := sum[r.Key]; s != nil {
			s.Rx += r.Rx
			s.Tx += r.Tx
		} else {
			c := r
			sum[r.Key] = &c
		}
	}
	for _, r := range totals.Records {
		add(r)
	}
	finished := map[Key]*Record{}
	var active []Activity
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "p-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(dir, name)
		var f processFile
		if readJSON(path, &f) != nil {
			_ = os.Remove(path)
			continue
		}
		if f.Boot != boot {
			_ = os.Remove(path) // counted before this boot
			continue
		}
		for _, r := range f.Records {
			add(r)
		}
		if alive(f) {
			active = append(active, f.Active...)
			continue
		}
		for _, r := range f.Records {
			if s := finished[r.Key]; s != nil {
				s.Rx += r.Rx
				s.Tx += r.Tx
			} else {
				c := r
				finished[r.Key] = &c
			}
		}
		_ = os.Remove(path)
		changed = true
	}
	if changed {
		merged := map[Key]*Record{}
		for _, r := range totals.Records {
			c := r
			merged[r.Key] = &c
		}
		for k, r := range finished {
			if m := merged[k]; m != nil {
				m.Rx += r.Rx
				m.Tx += r.Tx
			} else {
				merged[k] = r
			}
		}
		totals.Records = totals.Records[:0]
		for _, r := range merged {
			totals.Records = append(totals.Records, *r)
		}
	}
	out := Snapshot{Since: totals.Since, Counted: totals.Created, Records: []Record{}, Active: mergeActivities(active)}
	for _, r := range sum {
		out.Records = append(out.Records, *r)
		if !r.Inner {
			out.WireRx += r.Rx
			out.WireTx += r.Tx
		}
	}
	if uid != nil {
		other := [2]int64{uid[0] - out.WireRx, uid[1] - out.WireTx}
		if totals.UIDBase == nil {
			base := [2]int64{}
			if totals.Created-totals.Since > countingLate.Milliseconds() {
				base = [2]int64{max(other[0], 0), max(other[1], 0)}
			}
			totals.UIDBase = &base
			changed = true
		}
		rx, tx := max(other[0]-totals.UIDBase[0], 0), max(other[1]-totals.UIDBase[1], 0)
		if rx > 0 || tx > 0 {
			out.Records = append(out.Records, Record{
				Key: Key{Service: ServiceTerminal, Transport: TransportInternet, Link: DefaultLink()},
				Rx:  rx, Tx: tx,
			})
		}
	}
	if changed {
		if err := writeJSON(filepath.Join(dir, "totals.json"), totals); err != nil {
			return Snapshot{}, err
		}
	}
	now := time.Now()
	// Android's samples need the UID counts so the terminal's share is in every one.
	samples := sampleHistory(dir, boot, totals.Since, out.Records, now, uid != nil || runtime.GOOS != "android")
	out.Windows = map[string]Window{}
	for name, span := range windowSpans {
		out.Windows[name] = window(samples, boot, totals.Since, totals.Created, out.Records, now, span)
	}
	return out, nil
}

func alive(f processFile) bool {
	if f.PID == os.Getpid() {
		return true
	}
	if f.Start != "" {
		return procStart(f.PID) == f.Start
	}
	// No /proc: trust a recent file.
	return time.Since(time.UnixMilli(f.Updated)) < 5*time.Minute
}

// procStart is the process start time from /proc/PID/stat (field 22), "" where unavailable.
func procStart(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return ""
	}
	fields := strings.Fields(s[i+1:])
	if len(fields) < 20 {
		return ""
	}
	return fields[19]
}

func bootID() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// bootTime is when the device started: CLOCK_BOOTTIME (apps on Android cannot read
// /proc/uptime), then /proc/uptime, else now.
func bootTime() time.Time {
	if up, ok := uptime(); ok {
		return time.Now().Add(-up)
	}
	b, err := os.ReadFile("/proc/uptime")
	if err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if up, err := strconv.ParseFloat(f[0], 64); err == nil {
				return time.Now().Add(-time.Duration(up * float64(time.Second)))
			}
		}
	}
	return time.Now()
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}
