// Linux desktop readout: CPU from /proc/stat deltas, RAM from /proc/meminfo, GPU from amdgpu's gpu_busy_percent or the Intel i915 perf counters.
package sysstats

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// linuxSource reads what the Linux app's LinuxResourceSampler reads (app/lib/core/linux_shell.dart),
// plus the GPU: amdgpu's busy percentage, or Intel i915 engine busy time from the perf PMU
// (directly when allowed, else through Covey's CAP_PERFMON helper in state/bin). NVIDIA
// publishes no busy figure a user may read, so its GPU part stays unavailable.
type linuxSource struct {
	readFile func(string) ([]byte, error)
	glob     func(string) ([]string, error)
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error

	mu      sync.Mutex
	cpu     meter
	gpuPath string // "" until looked for; "-" when there is none

	// Intel: the PMU folder, the helper's path, how the last reading went ("direct",
	// "helper" or "" untried) and when to try again after both failed.
	i915Root   string
	i915Helper string
	i915Mode   string
	i915Retry  time.Time
	i915Busy   func(ctx context.Context, root string, window time.Duration) (int, string, error)
	i915Helped func(ctx context.Context, helper string) (int, string, error)
}

func newLinuxSource(state string) *linuxSource {
	l := &linuxSource{readFile: os.ReadFile, glob: filepath.Glob, now: time.Now, sleep: sleepCtx,
		i915Root: I915PMU, i915Busy: I915Busy, i915Helped: I915ViaHelper}
	if state != "" {
		l.i915Helper = filepath.Join(state, "bin", I915Helper)
	}
	return l
}

// intelGPU reads the Intel GPU's busiest engine: directly while this process may open the
// PMU, else through the helper; after both fail it waits a minute before trying again.
func (l *linuxSource) intelGPU(ctx context.Context) (int, string, bool) {
	if l.i915Root == "" || l.now().Before(l.i915Retry) {
		return 0, "", false
	}
	if _, err := os.Stat(l.i915Root); err != nil {
		l.i915Retry = l.now().Add(time.Minute)
		return 0, "", false
	}
	if l.i915Mode != "helper" {
		pct, engine, err := l.i915Busy(ctx, l.i915Root, 200*time.Millisecond)
		if err == nil {
			l.i915Mode = "direct"
			return pct, "i915 " + engine, true
		}
		if !errors.Is(err, ErrPMUDenied) {
			l.i915Retry = l.now().Add(time.Minute)
			return 0, "", false
		}
	}
	if l.i915Helper != "" {
		if pct, engine, err := l.i915Helped(ctx, l.i915Helper); err == nil {
			l.i915Mode = "helper"
			return pct, "i915 " + engine + " (helper)", true
		}
	}
	l.i915Mode = ""
	l.i915Retry = l.now().Add(time.Minute)
	return 0, "", false
}

func (l *linuxSource) sample(ctx context.Context, need Need) Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out Stats
	if need.RAM {
		if b, err := l.readFile("/proc/meminfo"); err == nil {
			out.setRAM(string(b))
		}
	}
	if need.GPU {
		if path := l.gpu(); path != "" {
			if pct, ok := l.readPercent(path); ok {
				out.GPUAvailable, out.GPUPercent, out.GPUSource = true, pct, path
			} else {
				l.gpuPath = "" // look again next time (driver reloaded, card removed)
			}
		} else if pct, src, ok := l.intelGPU(ctx); ok {
			out.GPUAvailable, out.GPUPercent, out.GPUSource = true, pct, src
		}
	}
	if need.CPU {
		measure(ctx, l.now, l.sleep, []probe{{
			m: &l.cpu,
			read: func(context.Context) (ticks, error) {
				b, err := l.readFile("/proc/stat")
				if err != nil {
					return ticks{}, err
				}
				if t, ok := parseProcStat(string(b)); ok {
					return t, nil
				}
				return ticks{}, errNoCounter
			},
			set: func(pct int) {
				out.CPUAvailable, out.CPUPercent, out.CPUSource = true, pct, "/proc/stat"
			},
		}})
	}
	return out
}

// gpu returns the first readable amdgpu busy-percent file.
func (l *linuxSource) gpu() string {
	if l.gpuPath == "" {
		l.gpuPath = "-"
		paths, _ := l.glob("/sys/class/drm/card*/device/gpu_busy_percent")
		for _, p := range paths {
			if _, ok := l.readPercent(p); ok {
				l.gpuPath = p
				break
			}
		}
	}
	if l.gpuPath == "-" {
		return ""
	}
	return l.gpuPath
}

func (l *linuxSource) readPercent(path string) (int, bool) {
	b, err := l.readFile(path)
	if err != nil {
		return 0, false
	}
	return parsePercent(string(b))
}

// parsePercent reads a sysfs percentage such as "37", "37 %" or "37%".
func parsePercent(s string) (int, bool) {
	f := strings.Fields(strings.ReplaceAll(s, "%", " "))
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil || math.IsNaN(v) {
		return 0, false
	}
	return clampPct(int(math.Round(v))), true
}

func clampPct(v int) int { return max(0, min(100, v)) }
