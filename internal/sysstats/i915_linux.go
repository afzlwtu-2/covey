// Intel GPU (i915) use from the kernel's engine busy counters, as intel_gpu_top reads them: the perf PMU needs CAP_PERFMON (or perf_event_paranoid <= 0), so an unprivileged agent asks Covey's small helper that holds only that capability.
package sysstats

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// I915PMU is the kernel's i915 perf PMU directory.
const I915PMU = "/sys/bus/event_source/devices/i915"

// I915Helper is the helper's file name in Covey's bin folder (state/bin).
const I915Helper = "covey-gpu-pmu"

// ErrPMUDenied means the PMU exists but this process may not open it.
var ErrPMUDenied = errors.New("the GPU counters need CAP_PERFMON")

type i915Engine struct {
	name   string
	config uint64
}

// i915Engines lists the PMU's per-engine busy counters (rcs0-busy, vcs0-busy…).
func i915Engines(root string) (uint32, int, []i915Engine, error) {
	raw, err := os.ReadFile(filepath.Join(root, "type"))
	if err != nil {
		return 0, 0, nil, err
	}
	typ, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil {
		return 0, 0, nil, err
	}
	cpu := 0
	if b, err := os.ReadFile(filepath.Join(root, "cpumask")); err == nil {
		first := strings.FieldsFunc(strings.TrimSpace(string(b)), func(r rune) bool { return r == ',' || r == '-' })
		if len(first) > 0 {
			cpu, _ = strconv.Atoi(first[0])
		}
	}
	paths, _ := filepath.Glob(filepath.Join(root, "events", "*-busy"))
	var out []i915Engine
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if cfg, ok := parsePMUConfig(string(b)); ok {
			out = append(out, i915Engine{name: strings.TrimSuffix(filepath.Base(p), "-busy"), config: cfg})
		}
	}
	if len(out) == 0 {
		return 0, 0, nil, errors.New("no i915 busy counters")
	}
	return uint32(typ), cpu, out, nil
}

// parsePMUConfig reads an event file such as "config=0x2000".
func parsePMUConfig(s string) (uint64, bool) {
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		if v, ok := strings.CutPrefix(part, "config="); ok {
			n, err := strconv.ParseUint(v, 0, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// I915Busy measures the busiest engine over window, in percent, with the engine's name.
func I915Busy(ctx context.Context, root string, window time.Duration) (int, string, error) {
	typ, cpu, engines, err := i915Engines(root)
	if err != nil {
		return 0, "", err
	}
	fds := make([]int, 0, len(engines))
	defer func() {
		for _, fd := range fds {
			unix.Close(fd)
		}
	}()
	for _, e := range engines {
		attr := unix.PerfEventAttr{Type: typ, Config: e.config}
		attr.Size = uint32(unsafe.Sizeof(attr))
		fd, err := unix.PerfEventOpen(&attr, -1, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
		if err != nil {
			if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
				return 0, "", ErrPMUDenied
			}
			return 0, "", fmt.Errorf("i915 %s: %w", e.name, err)
		}
		fds = append(fds, fd)
	}
	read := func() ([]uint64, error) {
		v := make([]uint64, len(fds))
		var b [8]byte
		for i, fd := range fds {
			if n, err := unix.Read(fd, b[:]); err != nil || n != 8 {
				return nil, fmt.Errorf("read i915 counter: %v", err)
			}
			v[i] = binary.NativeEndian.Uint64(b[:])
		}
		return v, nil
	}
	start := time.Now()
	a, err := read()
	if err != nil {
		return 0, "", err
	}
	select {
	case <-ctx.Done():
		return 0, "", ctx.Err()
	case <-time.After(window):
	}
	b, err := read()
	if err != nil {
		return 0, "", err
	}
	elapsed := time.Since(start).Nanoseconds()
	best, name := 0, ""
	for i := range engines {
		pct := engineBusyPercent(a[i], b[i], elapsed)
		if name == "" || pct > best {
			best, name = pct, engines[i].name
		}
	}
	return best, name, nil
}

// engineBusyPercent is busy nanoseconds over wall nanoseconds, clamped to 0..100.
func engineBusyPercent(before, after uint64, wallNs int64) int {
	if wallNs <= 0 || after < before {
		return 0
	}
	return clampPct(int((after - before) * 100 / uint64(wallNs)))
}

// I915ViaHelper runs Covey's helper (which holds CAP_PERFMON) for one reading.
func I915ViaHelper(ctx context.Context, helper string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, helper).Output()
	if err != nil {
		return 0, "", err
	}
	f := strings.Fields(string(out))
	if len(f) < 1 {
		return 0, "", errors.New("empty helper answer")
	}
	pct, err := strconv.Atoi(f[0])
	if err != nil {
		return 0, "", err
	}
	name := ""
	if len(f) > 1 {
		name = f[1]
	}
	return clampPct(pct), name, nil
}
