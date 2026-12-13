// Tests for the Intel i915 GPU reading: PMU parsing, busy percent and the direct/helper/retry fallback.
package sysstats

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParsePMUConfig(t *testing.T) {
	for in, want := range map[string]uint64{"config=0x2000\n": 0x2000, "config=0x0": 0, "event=0x1,config=12": 12} {
		if got, ok := parsePMUConfig(in); !ok || got != want {
			t.Fatalf("%q: got %d %v, want %d", in, got, ok, want)
		}
	}
	if _, ok := parsePMUConfig("event=0x1"); ok {
		t.Fatal("no config field must not parse")
	}
}

func TestEngineBusyPercent(t *testing.T) {
	if got := engineBusyPercent(100, 100+50_000_000, 100_000_000); got != 50 {
		t.Fatalf("got %d, want 50", got)
	}
	if got := engineBusyPercent(5, 1, 10); got != 0 {
		t.Fatalf("a counter going back must read 0, got %d", got)
	}
	if got := engineBusyPercent(0, 300, 100); got != 100 {
		t.Fatalf("busy beyond the window must clamp to 100, got %d", got)
	}
}

func TestI915EnginesReadsSysfs(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(root, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("type", "14\n")
	write("cpumask", "0\n")
	write("events/rcs0-busy", "config=0x0\n")
	write("events/vcs0-busy", "config=0x2000\n")
	write("events/rcs0-wait", "config=0x1\n")
	typ, cpu, engines, err := i915Engines(root)
	if err != nil || typ != 14 || cpu != 0 || len(engines) != 2 {
		t.Fatalf("got type %d cpu %d engines %v err %v", typ, cpu, engines, err)
	}
}

func TestIntelGPUFallsBackToHelperThenWaits(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	direct, helped := 0, 0
	l := &linuxSource{now: func() time.Time { return now }, i915Root: t.TempDir(), i915Helper: "/x/covey-gpu-pmu"}
	l.i915Busy = func(context.Context, string, time.Duration) (int, string, error) {
		direct++
		return 0, "", ErrPMUDenied
	}
	helperErr := error(nil)
	l.i915Helped = func(context.Context, string) (int, string, error) {
		helped++
		return 42, "rcs0", helperErr
	}
	pct, src, ok := l.intelGPU(context.Background())
	if !ok || pct != 42 || src != "i915 rcs0 (helper)" || l.i915Mode != "helper" {
		t.Fatalf("denied PMU must use the helper: %d %q %v %q", pct, src, ok, l.i915Mode)
	}
	if _, _, ok := l.intelGPU(context.Background()); !ok || direct != 1 || helped != 2 {
		t.Fatalf("once on the helper, skip the direct try: direct %d helped %d", direct, helped)
	}
	helperErr = errors.New("capability gone")
	if _, _, ok := l.intelGPU(context.Background()); ok {
		t.Fatal("a failing helper must report no GPU")
	}
	calls := direct + helped
	now = now.Add(30 * time.Second)
	if _, _, ok := l.intelGPU(context.Background()); ok || direct+helped != calls {
		t.Fatal("after both fail, wait a minute before trying again")
	}
	now = now.Add(31 * time.Second)
	helperErr = nil
	if _, _, ok := l.intelGPU(context.Background()); !ok || direct+helped != calls+2 {
		t.Fatalf("after a minute, try direct then the helper again (calls %d)", direct+helped-calls)
	}
}

func TestIntelGPUDirectWhenAllowed(t *testing.T) {
	l := &linuxSource{now: time.Now, i915Root: t.TempDir()}
	l.i915Busy = func(context.Context, string, time.Duration) (int, string, error) { return 7, "vcs0", nil }
	l.i915Helped = func(context.Context, string) (int, string, error) {
		t.Fatal("the helper must not run when the PMU is readable")
		return 0, "", nil
	}
	if pct, src, ok := l.intelGPU(context.Background()); !ok || pct != 7 || src != "i915 vcs0" {
		t.Fatalf("got %d %q %v", pct, src, ok)
	}
}

func TestNoIntelPMUNoGPU(t *testing.T) {
	l := &linuxSource{now: time.Now, i915Root: filepath.Join(t.TempDir(), "missing")}
	l.i915Busy = func(context.Context, string, time.Duration) (int, string, error) {
		t.Fatal("no PMU, no read")
		return 0, "", nil
	}
	if _, _, ok := l.intelGPU(context.Background()); ok {
		t.Fatal("no PMU must report no GPU")
	}
}
