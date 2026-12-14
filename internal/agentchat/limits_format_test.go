// Tests for shared agent rate-limit formatting and model filtering.
package agentchat

import (
	"strings"
	"testing"
	"time"
)

func TestFormatLimitsAndWindowHelpers(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	limits := []Limit{
		{Window: "5h", UsedPercent: 78, ResetsAt: now.Add(2 * time.Hour).Unix()},
		{Window: "week · Opus", UsedPercent: 95, ResetsAt: now.Add(26 * time.Hour).Unix()},
		{Window: "week · Sonnet", UsedPercent: 7, ResetsAt: now.Add(4*24*time.Hour + 6*time.Hour).Unix()},
	}

	plain := FormatLimits(limits, "claude-sonnet-4", now, false)
	if plain != "5h 22% left ↻2h · wk 93% left ↻4d 6h" {
		t.Fatalf("plain = %q", plain)
	}

	colored := FormatLimits(limits, "claude-opus-4", now, true)
	if !strings.Contains(colored, ansiRed+"5% left"+ansiReset) {
		t.Fatalf("colored opus should highlight red: %q", colored)
	}
	if !strings.Contains(colored, ansiAmber+"22% left"+ansiReset) {
		t.Fatalf("colored 5h should highlight amber: %q", colored)
	}

	if !LimitAppliesToModel("week · other models", "claude-sonnet") {
		t.Fatal("other models should apply to claude")
	}
	if LimitAppliesToModel("week · other models", "gemini-2.5-pro") {
		t.Fatal("other models should not apply to gemini")
	}
	if CodexWindowName(300) != "5h" || CodexWindowName(1440) != "day" || CodexWindowName(7*1440) != "week" || CodexWindowName(30*1440) != "month" {
		t.Fatal("unexpected CodexWindowName mapping")
	}
}
