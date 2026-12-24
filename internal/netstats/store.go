// Keeps each Covey process's byte counts in STATE/netstats and adds them up since the device started.
package netstats

import (
	"encoding/json"
	"errors"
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
	// UIDLast is that difference at the last read (UIDRead, Unix milliseconds). What it grew by
	// while no terminal program could use the network is protocol overhead and other app
	// traffic, not the terminal's: it moves into UIDBase.
	UIDLast *[2]int64 `json:"uid_last,omitempty"`
	UIDRead int64     `json:"uid_read,omitempty"`
}

// TerminalBusy reports whether a program in Covey's terminal may be using the network now.
// The Android agent sets it; elsewhere every UID byte Covey did not carry is the terminal's.
var TerminalBusy = func() bool { return true }

// busyFile records when the agent last saw a terminal program that may use the network, so
// a download that ran between two reads still counts as the terminal's.
const busyFile = "terminal-busy"

// MarkTerminalBusy notes that a terminal program may be using the network now.
func MarkTerminalBusy(state string) {
	dir := Dir(state)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, busyFile), []byte(strconv.FormatInt(time.Now().UnixMilli(), 10)), 0o600)
}

// terminalBusySince reports whether the terminal may have used the network since since.
func terminalBusySince(dir string, since int64) bool {
	if TerminalBusy() {
		return true
	}
	b, err := os.ReadFile(filepath.Join(dir, busyFile))
	if err != nil {
		return false
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return err == nil && at >= since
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

// GatewaySummary describes the active unified network gateway state for Home's traffic card.
type GatewaySummary struct {
	Mode      string `json:"mode"`
	Active    bool   `json:"active"`
	Proxy     bool   `json:"proxy,omitempty"`
	Scopes    int    `json:"scopes,omitempty"`
	DenyCount int    `json:"deny_count,omitempty"`
	PeerRules int    `json:"peer_rules,omitempty"`
	Blocked   int64  `json:"blocked,omitempty"`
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
	// Reset is when the owner last zeroed the windows' totals (Unix milliseconds, 0 never).
	Reset int64 `json:"reset,omitempty"`
	// Metered is whether this device's network costs data now, decided as for tool updates
	// (the owner's free Wi-Fi list, else the system's flag); Network says why. The netstats
	// command fills both in.
	Metered bool   `json:"metered"`
	Network string `json:"network,omitempty"`
	// TerminalMeasured reports whether terminal/agent traffic is counted on this device
	// (Android UID / VPN counters, or Linux process proxy / scope counters).
	TerminalMeasured bool `json:"terminal_measured,omitempty"`
	// Gateway summarizes the unified outbound/process gateway state for Home's traffic card.
	Gateway *GatewaySummary `json:"gateway,omitempty"`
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
	return readUID(state, uid, terminalBusySince, false)
}

// ErrResetNeedsUID refuses a reset on Android without the app UID's counts: the reset would
// miss the terminal's share, and the windows would count it again from boot.
var ErrResetNeedsUID = errors.New("netstats reset needs the app UID's bytes since boot on Android")

// ResetTotals zeroes the day and week totals from now on, for every view and across restarts
// (STATE/netstats/history.json). The counts since boot, and so the live rates, are kept. uid
// is as for ReadUID.
func ResetTotals(state string, uid *[2]int64) (Snapshot, error) {
	if uid == nil && runtime.GOOS == "android" {
		return Snapshot{}, ErrResetNeedsUID
	}
	return readUID(state, uid, terminalBusySince, true)
}

// CloseTerminalInterval settles the UID bytes since the last read as the terminal's (busy) or
// not, at the moment the terminal turns busy or idle, so a quiet stretch's overhead and a
// download's bytes land on the right side even when nothing read the counters in between.
func CloseTerminalInterval(state string, uid [2]int64, busy bool) {
	_, _ = readUID(state, &uid, func(string, int64) bool { return busy }, false)
}

func readUID(state string, uid *[2]int64, busySince func(dir string, since int64) bool, resetTotals bool) (Snapshot, error) {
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
		} else if last := totals.UIDLast; last != nil && !busySince(dir, totals.UIDRead) {
			// Nothing in the terminal could have used the network since the last read.
			totals.UIDBase[0] += max(other[0]-last[0], 0)
			totals.UIDBase[1] += max(other[1]-last[1], 0)
		}
		if totals.UIDLast == nil || *totals.UIDLast != other {
			totals.UIDLast = &other
			totals.UIDRead = time.Now().UnixMilli()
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
	h := sampleHistory(dir, boot, totals.Since, out.Records, now, uid != nil || runtime.GOOS != "android")
	if resetTotals {
		if h, err = resetHistory(dir, h, boot, totals.Since, out.Records, now); err != nil {
			return Snapshot{}, err
		}
	}
	out.Reset = h.Reset
	out.Windows = map[string]Window{}
	for name, span := range windowSpans {
		out.Windows[name] = window(h.Samples, boot, totals.Since, totals.Created, h.Reset, out.Records, now, span)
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
var bootTime = func() time.Time {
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
