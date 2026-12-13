// Keeps hourly samples of the counts so Home can show the last 24 hours or 7 days instead of everything since boot.
package netstats

import (
	"path/filepath"
	"sort"
	"time"
)

// Window is the traffic in a recent period. Since is when the period starts, or when
// samples start if Covey has not been counting that long.
type Window struct {
	Since   int64    `json:"since"`
	Records []Record `json:"records"`
}

type historySample struct {
	At      int64    `json:"at"`    // Unix milliseconds
	Boot    string   `json:"boot"`  // boot_id: counts restart at each boot
	Since   int64    `json:"since"` // when that boot started
	Records []Record `json:"records"`
}

type historyFile struct {
	Samples []historySample `json:"samples"`
	// Reset is when the owner last zeroed the totals (Unix milliseconds): no window starts
	// before it. A sample taken at that moment holds the counts the windows subtract.
	Reset int64 `json:"reset,omitempty"`
}

const (
	historyEvery = 55 * time.Minute
	historyKeep  = 8 * 24 * time.Hour
)

// Windows reported with every snapshot.
var windowSpans = map[string]time.Duration{"day": 24 * time.Hour, "week": 7 * 24 * time.Hour}

// sampleHistory adds an hourly sample of cur (this boot's counts) and returns the history.
// It runs under the store lock. record is false where cur lacks the terminal's share
// (Android without the app's UID counts), so samples stay comparable.
func sampleHistory(dir, boot string, since int64, cur []Record, now time.Time, record bool) historyFile {
	path := filepath.Join(dir, "history.json")
	var h historyFile
	_ = readJSON(path, &h)
	if !record {
		return h
	}
	if n := len(h.Samples); n > 0 && h.Samples[n-1].Boot == boot && now.UnixMilli()-h.Samples[n-1].At < historyEvery.Milliseconds() {
		return h
	}
	cut := now.Add(-historyKeep).UnixMilli()
	kept := h.Samples[:0]
	for _, s := range h.Samples {
		if s.At >= cut {
			kept = append(kept, s)
		}
	}
	h.Samples = append(kept, historySample{At: now.UnixMilli(), Boot: boot, Since: since, Records: append([]Record(nil), cur...)})
	_ = writeJSON(path, h)
	return h
}

// resetHistory zeroes the windows from now on: it records cur as the counts every window
// subtracts and marks now as the earliest start. It runs under the store lock.
func resetHistory(dir string, h historyFile, boot string, since int64, cur []Record, now time.Time) (historyFile, error) {
	h.Samples = append(h.Samples, historySample{At: now.UnixMilli(), Boot: boot, Since: since, Records: append([]Record(nil), cur...)})
	h.Reset = now.UnixMilli()
	return h, writeJSON(filepath.Join(dir, "history.json"), h)
}

// window works out the traffic in the span before now from the samples and the current counts.
// Within each boot the counts only grow, so a period's traffic is the last count minus the
// count when the period started (zero if the boot started inside it).
//
// counted is when counting started this boot: before the first sample, everything counted
// since then is in the period if counting started inside it. reset is when the owner last
// zeroed the totals: the period starts no earlier.
func window(samples []historySample, boot string, since, counted, reset int64, cur []Record, now time.Time, span time.Duration) Window {
	start := max(now.Add(-span).UnixMilli(), reset)
	// Group by boot, in time order, with the current counts as this boot's last sample.
	byBoot := map[string][]historySample{}
	var order []string
	for _, s := range samples {
		if _, ok := byBoot[s.Boot]; !ok {
			order = append(order, s.Boot)
		}
		byBoot[s.Boot] = append(byBoot[s.Boot], s)
	}
	if _, ok := byBoot[boot]; !ok {
		order = append(order, boot)
	}
	byBoot[boot] = append(byBoot[boot], historySample{At: now.UnixMilli(), Boot: boot, Since: since, Records: cur})

	covered := start
	sum := map[Key]*Record{}
	for _, b := range order {
		list := byBoot[b]
		sort.SliceStable(list, func(i, j int) bool { return list[i].At < list[j].At })
		last := list[len(list)-1]
		if last.At < start {
			continue
		}
		// The count when the period started: the newest sample at or before it, nothing if
		// the boot began inside the period, else the oldest sample (counting began later).
		var base []Record
		switch first := list[0]; {
		case first.Since >= start:
		case first.At <= start:
			for _, s := range list {
				if s.At <= start {
					base = s.Records
				}
			}
		case b == boot && counted >= start:
			if counted > covered {
				covered = counted
			}
		default:
			base = first.Records
			if first.At > covered {
				covered = first.At
			}
		}
		end := map[Key]Record{}
		for _, s := range list { // a key missing from the newest sample keeps its last count
			for _, r := range s.Records {
				end[r.Key] = r
			}
		}
		from := map[Key]Record{}
		for _, r := range base {
			from[r.Key] = r
		}
		for k, r := range end {
			rx, tx := max(r.Rx-from[k].Rx, 0), max(r.Tx-from[k].Tx, 0)
			if rx == 0 && tx == 0 {
				continue
			}
			if s := sum[k]; s != nil {
				s.Rx += rx
				s.Tx += tx
			} else {
				sum[k] = &Record{Key: k, Rx: rx, Tx: tx}
			}
		}
	}
	out := Window{Since: covered, Records: []Record{}}
	for _, r := range sum {
		out.Records = append(out.Records, *r)
	}
	sort.Slice(out.Records, func(i, j int) bool { return keyLess(out.Records[i].Key, out.Records[j].Key) })
	return out
}

func keyLess(a, b Key) bool {
	if a.Service != b.Service {
		return a.Service < b.Service
	}
	if a.Transport != b.Transport {
		return a.Transport < b.Transport
	}
	if a.Link != b.Link {
		return a.Link < b.Link
	}
	if a.Peer != b.Peer {
		return a.Peer < b.Peer
	}
	if a.Feature != b.Feature {
		return a.Feature < b.Feature
	}
	return !a.Inner && b.Inner
}
