// Parses /proc/stat and /proc/meminfo and turns two counter readings into a busy percentage.
package sysstats

import (
	"bufio"
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// ticks is a pair of cumulative counters: time spent idle and time overall.
type ticks struct{ idle, total uint64 }

// parseCPULine reads the aggregate "cpu " line of /proc/stat like the Android app
// does: the total is user..steal (guest time is already inside user and nice), idle
// is idle plus iowait.
func parseCPULine(line string) (ticks, bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return ticks{}, false
	}
	var t ticks
	for i := 1; i < len(f) && i <= 8; i++ {
		v, err := strconv.ParseUint(f[i], 10, 64)
		if err != nil {
			return ticks{}, false
		}
		t.total += v
		if i == 4 || i == 5 {
			t.idle += v
		}
	}
	return t, t.total > 0
}

// parseProcStat finds the aggregate cpu line in the text of /proc/stat.
func parseProcStat(text string) (ticks, bool) {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "cpu ") {
			return parseCPULine(line)
		}
	}
	return ticks{}, false
}

// memory is /proc/meminfo's total and available memory, in KiB.
type memory struct{ totalKB, availableKB uint64 }

func parseMeminfo(text string) (memory, bool) {
	var m memory
	var haveAvail bool
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		switch name {
		case "MemTotal":
			m.totalKB = v
		case "MemAvailable":
			m.availableKB, haveAvail = v, true
		}
	}
	return m, m.totalKB > 0 && haveAvail
}

// setRAM fills the RAM part from /proc/meminfo's text: used is MemTotal − MemAvailable.
func (s *Stats) setRAM(text string) {
	m, ok := parseMeminfo(text)
	if !ok {
		return
	}
	used := m.totalKB - min(m.availableKB, m.totalKB)
	s.RAMAvailable = true
	s.RAMPercent = int(math.Round(float64(used) * 100 / float64(m.totalKB)))
	s.RAMUsedGB = round2(float64(used) / (1024 * 1024))
	s.RAMTotalGB = round2(float64(m.totalKB) / (1024 * 1024))
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// busyPercent is the share of the time between two readings that was not idle.
func busyPercent(prev, cur ticks) (int, bool) {
	if cur.total <= prev.total {
		return 0, false
	}
	dt := cur.total - prev.total
	var di uint64
	if cur.idle > prev.idle {
		di = min(cur.idle-prev.idle, dt)
	}
	return int(math.Round(float64(dt-di) * 100 / float64(dt))), true
}

// meter keeps the previous reading of one counter so the next one gives a percentage.
type meter struct {
	prev ticks
	at   time.Time
	have bool
}

// fresh reports whether the previous reading is recent enough to measure against.
func (m *meter) fresh(now time.Time) bool {
	return m.have && now.Sub(m.at) <= meterMaxAge && now.Sub(m.at) >= 0
}

// next records cur and returns the percentage since the previous reading, when fresh.
func (m *meter) next(cur ticks, now time.Time) (int, bool) {
	var pct int
	ok := false
	if m.fresh(now) {
		pct, ok = busyPercent(m.prev, cur)
	}
	m.prev, m.at, m.have = cur, now, true
	return pct, ok
}

func (m *meter) reset() { *m = meter{} }

// sleepCtx waits d unless ctx ends first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// probe is one counter measured as a busy percentage (the CPU, or a GPU residency).
type probe struct {
	m    *meter
	read func(ctx context.Context) (ticks, error)
	set  func(pct int)
}

var errNoCounter = errors.New("counter unreadable")

// measure reads every probe; those without a fresh earlier reading are read again
// after gap, so the first request already gets a figure.
func measure(ctx context.Context, now func() time.Time, sleep func(context.Context, time.Duration) error, probes []probe) {
	var again []probe
	for _, p := range probes {
		cur, err := p.read(ctx)
		if err != nil {
			p.m.reset()
			continue
		}
		if pct, ok := p.m.next(cur, now()); ok {
			p.set(pct)
		} else {
			again = append(again, p)
		}
	}
	if len(again) == 0 || sleep(ctx, gap) != nil {
		return
	}
	for _, p := range again {
		cur, err := p.read(ctx)
		if err != nil {
			p.m.reset()
			continue
		}
		if pct, ok := p.m.next(cur, now()); ok {
			p.set(pct)
		}
	}
}
