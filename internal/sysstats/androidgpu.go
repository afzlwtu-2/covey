// Android GPU sources (MediaTek ged, Qualcomm kgsl, Mali devfreq) and their busy figure, ported from the app's terminalSystemStats in MainActivity.kt.
package sysstats

import (
	"math"
	"strconv"
	"strings"
)

// gpuSrc is the GPU counter a device has: kind "ged" (MediaTek utilization, scaled by the
// measured clock), "kgsl" (a busy percentage) or "freq" (Mali devfreq clock over its maximum).
type gpuSrc struct {
	kind      string
	primary   string
	secondary string
	maxKhz    int64
}

const (
	gedUtil    = "/sys/kernel/ged/hal/gpu_utilization"
	gedStatus  = "/proc/gpufreqv2/gpufreq_status"
	gedOppList = "/proc/gpufreqv2/gpu_working_opp_table"
	maliGlob   = "/sys/class/devfreq/*mali*/cur_freq"
)

// kgslPaths hold a plain busy percentage, in the order the app tries them.
var kgslPaths = []string{
	"/sys/class/kgsl/kgsl-3d0/gpu_busy_percentage",
	"/sys/kernel/gpu/gpu_busy",
	"/sys/module/ged/parameters/gpu_loading",
}

// gpuInitScript finds the GPU counter in a privileged shell, as the app's stats shell does.
const gpuInitScript = "if [ -r " + gedUtil + " ]; then " +
	"echo '@@GPU:ged:" + gedUtil + ":" + gedStatus + "'; " +
	"if [ -r " + gedOppList + " ] && IFS= read -r opp0 < " + gedOppList + "; then " +
	"echo \"@@MAXOPP:$opp0\"; fi; " +
	"elif [ -r /sys/class/kgsl/kgsl-3d0/gpu_busy_percentage ]; then " +
	"echo '@@GPU:kgsl:/sys/class/kgsl/kgsl-3d0/gpu_busy_percentage:'; " +
	"elif [ -r /sys/kernel/gpu/gpu_busy ]; then " +
	"echo '@@GPU:kgsl:/sys/kernel/gpu/gpu_busy:'; " +
	"elif [ -r /sys/module/ged/parameters/gpu_loading ]; then " +
	"echo '@@GPU:kgsl:/sys/module/ged/parameters/gpu_loading:'; " +
	"else for f in " + maliGlob + "; do " +
	"[ -r \"$f\" ] && echo \"@@GPU:freq:$f:${f%cur_freq}max_freq\" && break; done; fi"

// parseGPUInit reads the @@GPU and @@MAXOPP lines gpuInitScript prints.
func parseGPUInit(lines []string) gpuSrc {
	var g gpuSrc
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, "@@GPU:"); ok {
			p := strings.SplitN(rest, ":", 3)
			g.kind, g.primary, g.secondary = p[0], at(p, 1), at(p, 2)
		}
		if rest, ok := strings.CutPrefix(l, "@@MAXOPP:"); ok {
			g.maxKhz = oppKhz(rest)
		}
	}
	if g.primary == "" {
		return gpuSrc{}
	}
	return g
}

func at(p []string, i int) string {
	if i < len(p) {
		return p[i]
	}
	return ""
}

// oppKhz reads the clock of an OPP table line such as "[00] freq: 1400000, volt: …".
func oppKhz(line string) int64 {
	_, after, ok := strings.Cut(line, "freq:")
	if !ok {
		return 0
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(strings.Split(after, ",")[0]), 10, 64)
	return v
}

// gpuSampleScript prints the prefixed readings parseGPULines takes, for a shell.
func gpuSampleScript(g gpuSrc) string {
	var b strings.Builder
	switch g.kind {
	case "ged":
		b.WriteString("IFS= read -r g < " + shQuote(g.primary) + " 2>/dev/null && printf 'G:%s\\n' \"$g\"; ")
		if g.secondary != "" {
			b.WriteString("if [ -r " + shQuote(g.secondary) + " ]; then while IFS= read -r p; do case \"$p\" in " +
				"*REALOPP*) printf 'R:%s\\n' \"$p\";; *Power*State*) printf 'P:%s\\n' \"$p\"; break;; esac; done < " +
				shQuote(g.secondary) + "; fi; ")
		}
	case "kgsl":
		b.WriteString("IFS= read -r k < " + shQuote(g.primary) + " 2>/dev/null && printf 'K:%s\\n' \"$k\"; ")
	case "freq":
		b.WriteString("IFS= read -r f1 < " + shQuote(g.primary) + " 2>/dev/null && printf 'F1:%s\\n' \"$f1\"; ")
		if g.secondary != "" {
			b.WriteString("IFS= read -r f2 < " + shQuote(g.secondary) + " 2>/dev/null && printf 'F2:%s\\n' \"$f2\"; ")
		}
	}
	return strings.TrimSpace(b.String())
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// gpuDirectLines reads g's files in this process and prints the lines gpuSampleScript
// would, so both paths share parseGPULines.
func gpuDirectLines(g gpuSrc, readFile func(string) ([]byte, error)) []string {
	first := func(path string) (string, bool) {
		b, err := readFile(path)
		if err != nil {
			return "", false
		}
		line, _, _ := strings.Cut(string(b), "\n")
		return line, true
	}
	var out []string
	switch g.kind {
	case "ged":
		if l, ok := first(g.primary); ok {
			out = append(out, "G:"+l)
		}
		if b, err := readFile(g.secondary); g.secondary != "" && err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if strings.Contains(l, "REALOPP") {
					out = append(out, "R:"+l)
				} else if powerState(l) {
					out = append(out, "P:"+l)
					break
				}
			}
		}
	case "kgsl":
		if l, ok := first(g.primary); ok {
			out = append(out, "K:"+l)
		}
	case "freq":
		if l, ok := first(g.primary); ok {
			out = append(out, "F1:"+l)
		}
		if l, ok := first(g.secondary); g.secondary != "" && ok {
			out = append(out, "F2:"+l)
		}
	}
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	return out
}

// powerState matches the shell pattern *Power*State*.
func powerState(l string) bool {
	i := strings.Index(l, "Power")
	return i >= 0 && strings.Contains(l[i+len("Power"):], "State")
}

// parseGPULines turns the prefixed readings into a busy percentage the way the app does:
// ged utilization scaled by the measured clock over the top OPP (0 while powered down),
// else the kgsl percentage, else the devfreq clock over its maximum. ok is false when
// nothing was read.
func parseGPULines(lines []string, maxKhz int64) (int, bool) {
	gedBusy, gedBlock, gedIdle := -1, 0, -1
	powered := true
	fmeter := int64(-1)
	kgsl := -1
	var cur, maxF int64
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "G:"):
			f := strings.Fields(strings.TrimPrefix(l, "G:"))
			if b, err := strconv.Atoi(at(f, 0)); err == nil {
				gedBusy = clampPct(b)
				gedBlock = 0
				if v, err := strconv.Atoi(at(f, 1)); err == nil {
					gedBlock = clampPct(v)
				}
				gedIdle = -1
				if v, err := strconv.Atoi(at(f, 2)); err == nil {
					gedIdle = clampPct(v)
				}
			}
		case strings.HasPrefix(l, "R:"):
			fmeter = -1
			if _, after, ok := strings.Cut(l, "FmeterFreq:"); ok {
				if v, err := strconv.ParseInt(strings.TrimSpace(strings.Split(after, ",")[0]), 10, 64); err == nil {
					fmeter = v
				}
			}
		case strings.HasPrefix(l, "P:"):
			if strings.Contains(l, "Active: 0") || strings.Contains(l, "PowerCount: 0") {
				powered = false
			}
		case strings.HasPrefix(l, "K:"):
			f := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(l, "K:"), "%", ""))
			if v, err := strconv.Atoi(at(f, 0)); err == nil {
				kgsl = clampPct(v)
			}
		case strings.HasPrefix(l, "F1:"):
			cur, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(l, "F1:")), 10, 64)
		case strings.HasPrefix(l, "F2:"):
			maxF, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(l, "F2:")), 10, 64)
		}
	}
	switch {
	case gedBusy >= 0:
		if !powered || fmeter == 0 || (gedBusy == 100 && gedBlock == 0 && gedIdle == 0 && fmeter <= 0) {
			return 0, true
		}
		if maxKhz > 0 && fmeter > 0 {
			return clampPct(int(int64(gedBusy) * min(fmeter, maxKhz) / maxKhz)), true
		}
		return gedBusy, true
	case kgsl >= 0:
		if !powered && kgsl == 100 {
			return 0, true
		}
		return kgsl, true
	case maxF > 0:
		if !powered {
			return 0, true
		}
		return clampPct(int(math.Round(float64(cur) * 100 / float64(maxF)))), true
	}
	return 0, false
}

// detectGPUDirect finds a GPU counter this process can read itself, in the app's order.
func detectGPUDirect(readFile func(string) ([]byte, error), glob func(string) ([]string, error)) gpuSrc {
	readable := func(p string) bool { _, err := readFile(p); return err == nil }
	if readable(gedUtil) {
		g := gpuSrc{kind: "ged", primary: gedUtil, secondary: gedStatus}
		if b, err := readFile(gedOppList); err == nil {
			line, _, _ := strings.Cut(string(b), "\n")
			g.maxKhz = oppKhz(line)
		}
		return g
	}
	for _, p := range kgslPaths {
		if readable(p) {
			return gpuSrc{kind: "kgsl", primary: p}
		}
	}
	paths, _ := glob(maliGlob)
	for _, p := range paths {
		if readable(p) {
			return gpuSrc{kind: "freq", primary: p, secondary: strings.TrimSuffix(p, "cur_freq") + "max_freq"}
		}
	}
	return gpuSrc{}
}
