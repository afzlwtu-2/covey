// Linux desktop readout: CPU from /proc/stat deltas, RAM from /proc/meminfo and GPU from amdgpu's gpu_busy_percent.
package sysstats

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// linuxSource reads what the Linux app's LinuxResourceSampler reads (app/lib/core/linux_shell.dart),
// plus the GPU where the kernel reports a real busy percentage. Intel (i915, xe) and NVIDIA
// GPUs publish no busy figure a user may read, so their GPU part stays unavailable.
type linuxSource struct {
	readFile func(string) ([]byte, error)
	glob     func(string) ([]string, error)
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error

	mu      sync.Mutex
	cpu     meter
	gpuPath string // "" until looked for; "-" when there is none
}

func newLinuxSource() *linuxSource {
	return &linuxSource{readFile: os.ReadFile, glob: filepath.Glob, now: time.Now, sleep: sleepCtx}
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
