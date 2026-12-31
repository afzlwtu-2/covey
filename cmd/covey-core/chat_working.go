//go:build !slim || agents || mcp

// The terminal chat screen's live lines, after the app's WorkingLine: each agent's spinner frames, Claude Code's spinner verbs, the turn's time and tokens, the command the agent runs, and short counts and durations.
package main

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentchat"
)

// workingFrames are each agent's spinner frames, after its terminal UI.
var workingFrames = map[string][]string{
	"claude": {"·", "✢", "✳", "✶", "✻", "✽", "✻", "✶", "✳", "✢"},
	"codex":  {"◐", "◓", "◑", "◒"},
	"agy":    {"◇", "◈", "◆", "◈"},
}

var defaultFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func framesFor(provider string) []string {
	if f, ok := workingFrames[agentFamily(provider)]; ok {
		return f
	}
	return defaultFrames
}

// claudeVerbs are Claude Code's own spinner verbs, one per turn, as the app shows them.
var claudeVerbs = strings.Fields(`Actioning Architecting Baking Beaming Befuddling Billowing Blanching Bloviating
Bootstrapping Bunning Cascading Catapulting Channeling Churning Cogitating Combobulating Composing
Concocting Cooking Crafting Crystallizing Cultivating Deciphering Deliberating Dilly-dallying
Discombobulating Doodling Drizzling Ebbing Effecting Elucidating Embellishing Fermenting
Fiddle-faddling Finagling Flibbertigibbeting Flummoxing Fluttering Forging Forming Frolicking
Frosting Galloping Garnishing Germinating Gitifying Grooving Gusting Harmonizing Honking
Hullaballooing Ideating Imagining Improvising Incubating Inferring Infusing Ionizing
Jitterbugging Julienning Kneading Leavening Levitating Manifesting Meandering Misting
Moonwalking Moseying Mustering Nebulizing Noodling Orbiting Orchestrating Perambulating
Percolating Perusing Philosophizing Pollinating Pontificating Pouncing Proofing Puttering
Puzzling Quantumizing Razzle-dazzling Razzmatazzing Recombobulating Reticulating Ruminating
Schlepping Scurrying Seasoning Shenaniganing Shimmying Simmering Skedaddling Sketching
Slithering Smooshing Sock-hopping Spinning Sprouting Stewing Sublimating Swirling Swooping
Symbioting Synthesizing Tempering Thundering Tomfoolering Topsy-turvying Transmuting Twisting
Unfurling Unraveling Waddling Warping Whirlpooling Whirring Wibbling Wrangling Zesting
Zigzagging`)

// workingVerb is this turn's verb: "Noodling…".
func workingVerb(info agentchat.Info) string {
	i := (info.TurnStarted / 1000) % int64(len(claudeVerbs))
	if i < 0 {
		i = 0
	}
	return claudeVerbs[i] + "…"
}

// elapsed is "1h 05m", "3m 07s" or "12s".
func elapsed(d time.Duration) string {
	if d < 0 {
		return "0s"
	}
	switch {
	case d >= time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h " + twoDigits(int(d/time.Minute)%60) + "m"
	case d >= time.Minute:
		return strconv.Itoa(int(d/time.Minute)) + "m " + twoDigits(int(d/time.Second)%60) + "s"
	}
	return strconv.Itoa(int(d/time.Second)) + "s"
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// tokenCount is "840", "84.3k" or "1.2M".
func tokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 1000:
		return strconv.FormatFloat(float64(n)/1e3, 'f', 1, 64) + "k"
	}
	return strconv.FormatInt(n, 10)
}

// workingStats is the turn's time and tokens: "(16m 19s · ↓ 84.3k tokens)", or "".
func workingStats(info agentchat.Info, now time.Time) string {
	var parts []string
	if info.TurnStarted > 0 {
		parts = append(parts, elapsed(now.Sub(time.UnixMilli(info.TurnStarted))))
	}
	if info.TurnTokens > 0 {
		parts = append(parts, "↓ "+tokenCount(info.TurnTokens)+" tokens")
	}
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.Join(parts, " · ") + ")"
}

var shellWrapper = regexp.MustCompile(`(?s)^(?:/usr)?(?:/bin/)?(?:ba|z)?sh -l?c (["'])(.*)$`)

// workingActivity is what the agent runs now (Codex's command, an ACP agent's tool), or ""
// for Claude, whose activity the verb already covers.
func workingActivity(info agentchat.Info) string {
	if agentFamily(info.Provider) == "claude" {
		return ""
	}
	a := strings.TrimSpace(info.Activity)
	if m := shellWrapper.FindStringSubmatch(a); m != nil {
		a = strings.TrimSuffix(m[2], m[1])
	}
	first, _, _ := strings.Cut(a, "\n")
	return strings.TrimSpace(first)
}

// contextPercent is how full the context is up to where the agent compacts by itself (0 when
// the agent does not say), as the app's usage ring counts it.
func contextPercent(u *agentchat.Usage) int {
	if u == nil || u.ContextSize <= 0 {
		return -1
	}
	limit := u.ContextSize
	if u.ContextCompactAt > 0 && u.ContextCompactAt < limit {
		limit = u.ContextCompactAt
	}
	p := int(float64(u.ContextUsed)*100/float64(limit) + 0.5)
	return min(max(p, 0), 100)
}

// isYoloMode: the permission mode approves everything (Claude's bypassPermissions, Codex's and
// ACP agents' YOLO, Covey's own).
func isYoloMode(id, name string) bool {
	return id == agentchat.CoveyYOLO || id == "yolo" || id == "bypassPermissions" || strings.Contains(strings.ToLower(name), "yolo")
}

// isDefaultWord: an empty or "default" choice, which New chat never picks.
func isDefaultWord(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return s == "" || s == "default" || s == "default permissions"
}
