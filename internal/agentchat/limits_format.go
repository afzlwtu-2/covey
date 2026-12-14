// Shared agent rate-limit window filtering, reset duration formatting, and terminal summary rendering.
package agentchat

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	ansiReset = "\x1b[0m"
	ansiGreen = "\x1b[32m"
	ansiAmber = "\x1b[33m"
	ansiRed   = "\x1b[31m"
)

// LimitAppliesToModel reports whether a limit window counts for model. Windows named for a
// model group ("week · Opus", "5h · Gemini", "week · other models") count only for that group;
// plain windows ("5h", "week", "month") count for every model. An empty model keeps them all.
func LimitAppliesToModel(window, model string) bool {
	_, group, ok := strings.Cut(window, "·")
	if !ok || model == "" {
		return true
	}
	group = strings.ToLower(strings.TrimSpace(group))
	model = strings.ToLower(model)
	if group == "other models" {
		return !strings.Contains(model, "gemini") && !strings.Contains(model, "argon")
	}
	return strings.Contains(model, group)
}

// CodexWindowName maps a Codex rate-limit duration in minutes to Covey's canonical window label.
func CodexWindowName(minutes int64) string {
	switch {
	case minutes > 0 && minutes <= 300:
		return "5h"
	case minutes > 300 && minutes <= 1440:
		return "day"
	case minutes > 1440 && minutes <= 7*1440:
		return "week"
	}
	return "month"
}

// FormatResetDuration formats a positive reset delta compactly ("4d 6h", "2h", "15m").
func FormatResetDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		if h := int(d.Hours()) % 24; h > 0 {
			return fmt.Sprintf("%dd %dh", int(d.Hours()/24), h)
		}
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", max(1, int(d.Minutes())))
}

// FormatLimits renders what is left of each window length applying to model, choosing the
// tightest window when several apply ("5h 22% left ↻2h · wk 93% left ↻4d 6h").
// When color is true, remaining percentages are wrapped in ANSI green/amber/red codes.
func FormatLimits(limits []Limit, model string, now time.Time, color bool) string {
	type w struct {
		label string
		used  float64
		reset int64
		order int
	}
	best := map[string]w{}
	for _, l := range limits {
		if !LimitAppliesToModel(l.Window, model) {
			continue
		}
		head := strings.TrimSpace(strings.SplitN(l.Window, "·", 2)[0])
		label, order := head, 9
		switch {
		case strings.HasPrefix(head, "5h") || strings.Contains(head, "hour"):
			label, order = "5h", 0
		case strings.HasPrefix(head, "week") || strings.HasPrefix(head, "7d"):
			label, order = "wk", 1
		case strings.HasPrefix(head, "month"):
			label, order = "mo", 2
		}
		if b, ok := best[label]; !ok || l.UsedPercent > b.used {
			best[label] = w{label, l.UsedPercent, l.ResetsAt, order}
		}
	}
	list := make([]w, 0, len(best))
	for _, b := range best {
		list = append(list, b)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].order != list[j].order {
			return list[i].order < list[j].order
		}
		return list[i].label < list[j].label
	})
	var out []string
	for _, b := range list {
		left := max(0, 100-int(math.Round(b.used)))
		var s string
		if color {
			c := ansiGreen
			switch {
			case left <= 10:
				c = ansiRed
			case left <= 30:
				c = ansiAmber
			}
			s = fmt.Sprintf("%s %s%d%% left%s", b.label, c, left, ansiReset)
		} else {
			s = fmt.Sprintf("%s %d%% left", b.label, left)
		}
		if b.reset > now.Unix() {
			s += " ↻" + FormatResetDuration(time.Unix(b.reset, 0).Sub(now))
		}
		out = append(out, s)
	}
	return strings.Join(out, " · ")
}
