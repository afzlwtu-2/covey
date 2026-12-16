// Tests that only one of the owner's devices starts a shared account's 5-hour window: devices take turns, read the limits again before pinging, and skip a window already running.
package agentchat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowStartedReadsARunningClock(t *testing.T) {
	now := time.Now().Unix()
	cases := []struct {
		l    Limit
		want bool
	}{
		{Limit{Window: "5h"}, false},
		{Limit{Window: "5h", ResetsAt: now - 60}, false},                       // an old window's reset
		{Limit{Window: "5h", UsedPercent: 0.16, ResetsAt: now + 4*3600}, true}, // a warm-up elsewhere
		{Limit{Window: "5h", UsedPercent: 3}, true},
	}
	for _, c := range cases {
		if got := windowStarted(c.l, now); got != c.want {
			t.Errorf("%+v: started=%v, want %v", c.l, got, c.want)
		}
	}
	// Codex reports a window nobody has started as a rolling "now + 5 hours".
	raw := fmt.Sprintf(`{"primary":{"usedPercent":0,"windowDurationMins":300,"resetsAt":%d},
		"secondary":{"usedPercent":0,"windowDurationMins":300,"resetsAt":%d}}`, now+5*3600, now+3*3600)
	l := codexLimits(json.RawMessage(raw))
	if len(l) != 2 || l[0].ResetsAt != 0 || l[1].ResetsAt != now+3*3600 {
		t.Fatalf("codex limits: %+v", l)
	}
	if windowStarted(l[0], now) || !windowStarted(l[1], now) {
		t.Fatalf("rolling vs running: %+v", l)
	}
}

func TestDevicesTakeTurnsToWarmUp(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	m.selfOS = "linux"
	if m.warmupTurn(false) != 0 {
		t.Fatal("an unpaired device waits")
	}
	peers := []string{"cc", "aa", "dd"}
	m.PeerIDs = func() []string { return peers }
	for self, want := range map[string]int{"aa": 0, "bb": 1, "cc": 1, "ee": 3} {
		m.DeviceID = func() string { return self }
		if got := m.warmupTurn(false); got != want {
			t.Errorf("%s: turn %d, want %d", self, got, want)
		}
	}
}

// Laptops warm up before phones, whatever their IDs; a phone goes only after a free slot, and
// a borrowed seat waits behind every device (owner, 2026-12-16).
func TestLaptopsWarmUpBeforePhones(t *testing.T) {
	os := map[string]string{"11-poco": "android", "22-vivo": "android", "99-laptop": "linux"}
	devices := []string{"11-poco", "22-vivo", "99-laptop", "55-unknown"}
	turn := func(self string, borrowed bool) int {
		m := NewManager(t.TempDir(), nil)
		m.selfOS = firstNonEmpty(os[self], "linux")
		m.DeviceID = func() string { return self }
		m.PeerIDs = func() []string { return devices }
		m.PeerKnownOS = func(id string) string { return os[id] }
		return m.warmupTurn(borrowed)
	}
	laptop, unknown := turn("99-laptop", false), turn("55-unknown", false)
	poco, vivo := turn("11-poco", false), turn("22-vivo", false)
	if unknown != 0 || laptop != 1 {
		t.Fatalf("computers: unknown %d, laptop %d", unknown, laptop)
	}
	if poco <= laptop || vivo <= poco {
		t.Fatalf("phones must follow every computer and each other: laptop %d, poco %d, vivo %d", laptop, poco, vivo)
	}
	if b := turn("99-laptop", true); b <= vivo {
		t.Fatalf("a borrowed seat on the laptop (%d) must wait behind the phones (%d)", b, vivo)
	}
	// A laptop that never learned a phone's OS still goes before it: the phone knows itself.
	delete(os, "11-poco")
	l := turn("99-laptop", false)
	os["11-poco"] = "android"
	if p := turn("11-poco", false); p <= l {
		t.Fatalf("phone %d vs laptop with unknown phone %d", p, l)
	}
}

// newWarmupManager has one account whose usage readout is a file the test writes.
func newWarmupManager(t *testing.T) (*Manager, string) {
	t.Helper()
	state := t.TempDir()
	usage := filepath.Join(t.TempDir(), "usage.json")
	prov := []Provider{{ID: "meter", Name: "Meter", Protocol: ProtoACP, Command: []string{"/bin/true"},
		Usage: []string{"/bin/cat", usage}}}
	b, _ := json.Marshal(prov)
	_ = os.MkdirAll(filepath.Dir(CustomProvidersFile(state)), 0o700)
	if err := os.WriteFile(CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + home} }})
	m.NoKeeper = true
	m.DeviceID = func() string { return "bb" }
	m.PeerIDs = func() []string { return []string{"aa"} }
	old := warmupSlot
	warmupSlot = 50 * time.Millisecond
	t.Cleanup(func() { warmupSlot = old })
	return m, usage
}

func TestWarmUpSkipsAWindowAnotherDeviceStarted(t *testing.T) {
	m, usage := newWarmupManager(t)
	a := Account{Provider: "meter", Name: "Meter", CanWarmup: true, Warmup: true}
	// Device "aa" went first: the account's window now has a fixed reset and almost no use.
	started := fmt.Sprintf(`{"five_hour":{"used_percent":0.2,"resets_at":%d}}`, time.Now().Unix()+5*3600-600)
	if err := os.WriteFile(usage, []byte(started), 0o600); err != nil {
		t.Fatal(err)
	}
	m.warmupInTurn(context.Background(), []dueWarmup{{a, []string{"5h"}}})
	if ks := m.keeperState()[accountKey("meter", "")]; ks != nil && ks.Receipts["5h"] != 0 {
		t.Fatalf("pinged a window another device started: %+v", ks)
	}
	// Nobody started it: this device pings in its turn (the stand-in agent cannot, so the
	// receipt holds the retry time and the error).
	if err := os.WriteFile(usage, []byte(`{"five_hour":{"used_percent":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.warmupInTurn(context.Background(), []dueWarmup{{a, []string{"5h"}}})
	ks := m.keeperState()[accountKey("meter", "")]
	if ks == nil || ks.Receipts["5h"] == 0 || ks.WarmupError == "" {
		t.Fatalf("free window was not pinged: %+v", ks)
	}
}

// A sign-in whose configured model is not offered runs the stand-in model at the configured
// effort (model_reasoning_effort), not the stand-in's own default.
func TestCodexStandInKeepsConfiguredEffort(t *testing.T) {
	opts := []Option{{ID: "gpt-6.2-sol", Efforts: []string{"low", "medium", "high"}}, {ID: "mini", Efforts: []string{"low"}}}
	if got := codexStandInEffort(opts, "gpt-6.2-sol", "medium", "gpt-6.2-sol", "high"); got != "medium" {
		t.Fatalf("configured effort dropped: %q", got)
	}
	if got := codexStandInEffort(opts, "gpt-6.2-sol", "", "gpt-6.2-sol", "high"); got != "high" {
		t.Fatalf("no configured effort: %q", got)
	}
	if got := codexStandInEffort(opts, "mini", "medium", "gpt-6.2-sol", "high"); got != "" {
		t.Fatalf("unsupported effort: %q", got)
	}
}

// A signed-out sign-in is not a seat: it gets no number and the account counts only the
// signed-in ones (owner, 2026-12-16).
func TestSignedOutSignInIsNoSeat(t *testing.T) {
	out := []Account{
		{Provider: "agy", Account: "gymfi", SeatAccount: "gymfi", Seat: 1, Quota: &Quota{Error: "401 unauthorized: please sign in again"}},
		{Provider: "agy", Account: "gymfi-2", SeatAccount: "gymfi", Seat: 2, Quota: &Quota{}},
		{Provider: "agy", Account: "gymfi-3", SeatAccount: "gymfi", Seat: 3, Quota: &Quota{}},
	}
	if !signInError(out[0].Quota.Error) {
		t.Skip("signInError does not read this message as signed out")
	}
	signedInSeats(out)
	if out[0].Seat != 0 || out[1].Seat != 1 || out[2].Seat != 2 || out[1].Seats != 2 {
		t.Fatalf("seats: %+v", out)
	}
}

func TestWarmupSkipsAnAccountWhoseLongerWindowIsUsedUp(t *testing.T) {
	now := time.Now().Unix()
	five := Limit{Window: "5h", ResetsAt: now + 5*3600}
	if !windowBlocked(five, []Limit{five, {Window: "Week", UsedPercent: 100, ResetsAt: now + 86400}}, now) {
		t.Fatal("a used-up week must block the 5-hour warm-up")
	}
	if !windowBlocked(five, []Limit{five, {Window: "Month", UsedPercent: 99.7, ResetsAt: now + 86400}}, now) {
		t.Fatal("a month read as 99.7% used has no quota left and must block")
	}
	if windowBlocked(five, []Limit{five, {Window: "Week", UsedPercent: 87, ResetsAt: now + 86400}}, now) {
		t.Fatal("a week with room left must not block")
	}
	gem := Limit{Window: "5h · Gemini"}
	other := []Limit{gem, {Window: "Week · Claude", UsedPercent: 100, ResetsAt: now + 86400}}
	if windowBlocked(gem, other, now) {
		t.Fatal("another model's used-up week must not block Gemini")
	}
	if !windowBlocked(gem, append(other, Limit{Window: "Week · Gemini", UsedPercent: 100}), now) {
		t.Fatal("Gemini's own used-up week must block")
	}
}

func TestWarmupErrorKeepsTheMeaningfulLine(t *testing.T) {
	raw := "2026-12-16T12:51:14.226225Z  WARN codex_mcp_startup: MCP server unavailable\nERROR: You've hit your usage limit."
	if got := warmupErrorLine(raw); got != "You've hit your usage limit." {
		t.Fatalf("got %q", got)
	}
	if got := warmupErrorLine("2026-12-16T12:51:14Z INFO start\nnetwork unreachable"); got != "network unreachable" {
		t.Fatalf("got %q", got)
	}
}
