// Tests that a chat carries its sign-in's last limits readout and Claude Code's auto-compact point.
package agentchat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestChatCarriesItsSigninLimits(t *testing.T) {
	m, _ := newMeterManager(t)
	mine := newSession(m, Info{ID: "a", Provider: "meter", Account: "work"})
	other := newSession(m, Info{ID: "b", Provider: "meter", Account: "home"})
	m.mu.Lock()
	m.sessions["a"], m.sessions["b"] = mine, other
	m.mu.Unlock()
	week := []Limit{{Window: "week", UsedPercent: 30}}
	m.cachedQuota(accountKey("meter", "work"), time.Hour, func() Quota { return Quota{Provider: "meter", Limits: week} })
	if got := mine.Info().AccountLimits; len(got) != 1 || got[0].UsedPercent != 30 {
		t.Fatalf("chat of that sign-in: %+v", got)
	}
	if got := other.Info().AccountLimits; got != nil {
		t.Fatalf("another sign-in's chat got %+v", got)
	}
	seq := mine.Info().Seq
	m.shareLimits(accountKey("meter", "work"), week)
	if mine.Info().Seq != seq {
		t.Fatal("the same readout changed the chat again")
	}
	if got := m.cachedLimits("meter", "work"); len(got) != 1 {
		t.Fatalf("cached limits: %+v", got)
	}
	if got := m.cachedLimits("meter", "none"); got != nil {
		t.Fatalf("unknown sign-in: %+v", got)
	}
}

func TestClaudeCompactPoint(t *testing.T) {
	for _, c := range []struct {
		max, ahead, threshold int64
		on                    bool
		want                  int64
	}{
		{1000000, 400000, 967000, true, 400000},
		{200000, 0, 167000, true, 167000},
		{1000000, 400000, 967000, false, 0},
		{200000, 0, 200000, true, 0},
	} {
		if got := claudeCompactPoint(c.max, c.ahead, c.threshold, c.on); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

func TestCodexCompactPoint(t *testing.T) {
	for _, c := range []struct{ window, limit, want int64 }{
		{570000, 575000, 540000}, // a 600k window with a 575k limit compacted past 540k
		{570000, 400000, 400000},
		{258400, 0, 244800}, // 272k models: 90% of the whole window
		{0, 575000, 0},
	} {
		if got := codexCompactPoint(c.window, c.limit); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

func TestRememberedCompactPoint(t *testing.T) {
	m := &Manager{State: t.TempDir(), pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "a", Provider: "claude"})
	s.update(func(i *Info) { i.Usage = &Usage{ContextUsed: 360000, ContextSize: 1000000} })
	if at := s.Info().Usage.ContextCompactAt; at != 400000 {
		t.Fatalf("Claude's model default before it reports, got %d", at)
	}
	m.rememberCompactPoint("claude", 1000000, 380000) // the owner's autoCompactWindow
	m.rememberCompactPoint("claude", 200000, 0)       // auto-compact off
	// A fresh read of the file (another run of the agent).
	compactMu.Lock()
	delete(compactSeen, m.State)
	compactMu.Unlock()
	s.update(func(i *Info) { i.Usage.ContextCompactAt = 0 }) // a reading without it
	if got := s.Info().Usage.ContextCompactAt; got != 380000 {
		t.Fatalf("1M chat: %d", got)
	}
	s.update(func(i *Info) { i.Usage.ContextCompactAt = 400000 })
	if pct := contextPercent(s.Info()); pct != 90 {
		t.Fatalf("360k of a 400k point: %v%%", pct)
	}
	b := newSession(m, Info{ID: "b", Provider: "claude"})
	b.update(func(i *Info) { i.Usage = &Usage{ContextUsed: 100000, ContextSize: 200000} })
	if got := b.Info().Usage.ContextCompactAt; got != 0 {
		t.Fatalf("auto-compact off stays off: %d", got)
	}
	c := newSession(m, Info{ID: "c", Provider: "codex"})
	c.update(func(i *Info) { i.Usage = &Usage{ContextSize: 1000000} })
	if got := c.Info().Usage.ContextCompactAt; got != 0 {
		t.Fatalf("another provider: %d", got)
	}
}

// fakeIDToken is an unsigned JWT whose payload carries email.
func fakeIDToken(email string) string {
	b, _ := json.Marshal(map[string]string{"email": email})
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".x"
}

func TestDefaultSigninHiddenWhenRepeatedOrSignedOut(t *testing.T) {
	m, _ := newTestManager(t)
	home := m.home()
	auth := func(acct, email string) string {
		return `{"tokens":{"account_id":"` + acct + `","id_token":"` + fakeIDToken(email) + `"}}`
	}
	writeFile(t, filepath.Join(home, ".codex", "auth.json"), auth("a1", "gem@example.com"))
	writeFile(t, filepath.Join(m.signinDir("codex", "gem"), "auth.json"), auth("a1", "gem@example.com"))
	writeFile(t, filepath.Join(m.signinDir("codex", "osama"), "auth.json"), auth("a2", "osama@example.com"))
	writeFile(t, filepath.Join(m.signinDir("claude", "team"), ".credentials.json"), `{"claudeAiOauth":{"refreshToken":"r1"}}`)

	list := func() []string {
		var out []string
		for _, a := range m.accountList(context.Background()) {
			out = append(out, a.Provider+"/"+a.Account)
		}
		return out
	}
	got := list()
	// Codex's default is the gem account; Claude Code's default holds no sign-in.
	for _, gone := range []string{"codex/", "claude/"} {
		if slices.Contains(got, gone) {
			t.Fatalf("%s listed: %v", gone, got)
		}
	}
	for _, want := range []string{"codex/gem", "codex/osama", "claude/team"} {
		if !slices.Contains(got, want) {
			t.Fatalf("%s missing: %v", want, got)
		}
	}

	// Another account in the default folder, and a signed-in Claude Code: both listed again.
	writeFile(t, filepath.Join(home, ".codex", "auth.json"), auth("a3", "other@example.com"))
	writeFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{"refreshToken":"r9"}}`)
	defaultSigninMu.Lock()
	clear(defaultSigninCache)
	defaultSigninMu.Unlock()
	got = list()
	for _, want := range []string{"codex/", "claude/"} {
		if !slices.Contains(got, want) {
			t.Fatalf("%s missing: %v", want, got)
		}
	}
}

// Lists show when a chat last did something: limits readouts and an idle agent going to sleep
// keep that time.
func TestQuietChangesKeepTheChatTime(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "a", Provider: "meter", Account: "work", Status: StatusIdle})
	s.update(func(i *Info) { i.Title = "done" })
	at := s.Info().Updated
	time.Sleep(5 * time.Millisecond)
	s.setAccountLimits("meter", "work", []Limit{{Window: "week", UsedPercent: 3}})
	s.updateQuiet(func(i *Info) { i.Status = StatusSleeping })
	if got := s.Info(); got.Updated != at || got.Status != StatusSleeping || len(got.AccountLimits) != 1 {
		t.Fatalf("quiet changes moved the time: %+v (want %d)", got, at)
	}
	s.update(func(i *Info) { i.Status = StatusWorking })
	if s.Info().Updated == at {
		t.Fatal("activity did not move the time")
	}
}

// The terminal's Codex sign-in and a Covey sign-in of the same account stay on the newest
// tokens: Codex rotates its refresh token, so the older copy would stay signed out.
func TestSameCodexAccountKeepsNewestTokens(t *testing.T) {
	m, _ := newTestManager(t)
	home := m.home()
	auth := func(refreshed, token string) string {
		return `{"last_refresh":"` + refreshed + `","tokens":{"account_id":"a1","id_token":"` + fakeIDToken("gem@example.com") + `","refresh_token":"` + token + `"}}`
	}
	def := filepath.Join(home, ".codex", "auth.json")
	held := filepath.Join(m.signinDir("codex", "gem"), "auth.json")
	writeFile(t, def, auth("2026-12-06T07:53:06.1Z", "new"))
	writeFile(t, held, auth("2026-11-11T07:14:22.0Z", "old"))
	defaultSigninMu.Lock()
	clear(defaultSigninCache)
	defaultSigninMu.Unlock()
	if same := m.defaultSignin("codex").same; same != "gem" {
		t.Fatalf("same account: %q", same)
	}
	if b, _ := os.ReadFile(held); !strings.Contains(string(b), `"new"`) {
		t.Fatalf("Covey copy kept the rotated token: %s", b)
	}
	// The Covey copy refreshed later: the terminal gets it.
	writeFile(t, held, auth("2026-12-13T12:00:00Z", "newer"))
	syncCodexCopies(def, held)
	if b, _ := os.ReadFile(def); !strings.Contains(string(b), `"newer"`) {
		t.Fatalf("terminal copy not updated: %s", b)
	}
}
