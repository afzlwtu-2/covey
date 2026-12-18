// Tests for MCP lists, account limits, unattended answers, loop mode, failover and Claude's background subagents.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultAnswerPicksRecommended(t *testing.T) {
	r := Request{Questions: []Question{
		{ID: "0", Question: "Color?", Options: []QOption{{Label: "Red"}, {Label: "Blue (Recommended)"}}},
		{ID: "1", Question: "Size?", Options: []QOption{{Label: "S"}, {Label: "M"}}},
		{ID: "2", Question: "Name?"},
	}}
	a := defaultAnswer(r, ModeUnattended, 0)
	if !strings.HasPrefix(a.Answers["0"][0], "Blue (Recommended)") || !strings.HasPrefix(a.Answers["1"][0], "S ") ||
		!strings.Contains(a.Answers["2"][0], "best judgment") || !strings.Contains(a.Answers["0"][0], "record this decision") {
		t.Fatalf("answers: %#v", a.Answers)
	}
}

func TestParseMCPText(t *testing.T) {
	agy := "NAME      TYPE   STATUS    COMMAND/URL\nfirebase  stdio  enabled   firebase mcp\nold       http   disabled  https://x\n"
	got := parseMCPText(agy)
	if len(got) != 2 || got[0].Name != "firebase" || !got[0].Enabled || got[1].Status != "disabled" || got[1].Enabled {
		t.Fatalf("agy: %#v", got)
	}
	qwen := "Configured MCP servers:\n\n✓ waydroid: /x/wmctl serve (stdio) - Connected\n✗ broken: node a.js (stdio) - Disconnected\n"
	got = parseMCPText(qwen)
	if len(got) != 2 || got[0].Name != "broken" || got[0].Status != "failed" || got[1].Status != "connected" || got[1].Transport != "stdio" {
		t.Fatalf("qwen: %#v", got)
	}
}

func TestAgyLimits(t *testing.T) {
	raw := `{"groups":[{"buckets":{"gemini-5h":{"remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
		"gemini-weekly":{"remaining_fraction":0.195,"reset_time":"2026-12-13T00:40:15Z"},
		"3p-5h":{"remaining_fraction":0.5,"reset_in_seconds":600},"argon-weekly":{"disabled":true,"remaining_fraction":1}}}]}`
	got := agyLimits([]byte(raw))
	by := map[string]Limit{}
	for _, l := range got {
		by[l.Window] = l
	}
	if len(got) != 3 || by["5h · Gemini"].ResetsAt != 0 || by["5h · Gemini"].UsedPercent != 0 ||
		int(by["week · Gemini"].UsedPercent+0.5) != 81 || by["5h · other models"].ResetsAt == 0 {
		t.Fatalf("limits: %#v", got)
	}
}

func TestClaudeMCPHidesConfig(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	list, err := m.MCP(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Servers) != 2 || !list.CanToggle || list.Servers[0].Name != "docs" || list.Servers[0].Transport != "http" ||
		list.Servers[1].Enabled || len(list.Servers[0].Tools) != 1 {
		t.Fatalf("list: %#v", list)
	}
	if _, err := m.SetMCP(info.ID, "off", true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetMCP(info.ID, "bad name;rm", true); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestClaudeBackgroundSubagent(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "run bg"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "background count", func(i Info, _ []Item) bool { return i.Background == 1 })
	_, items := waitFor(t, m, info.ID, "background turn", func(i Info, items []Item) bool {
		return i.Background == 0 && i.Status == StatusIdle && findText(items, KindText, "Background done")
	})
	var agent, sub *Item
	for i := range items {
		if items[i].ID == "t-tu9" {
			agent = &items[i]
		}
		if items[i].Parent == "t-tu9" {
			sub = &items[i]
		}
	}
	if agent == nil || agent.Agent == nil || agent.Agent.Status != "done" || agent.Agent.Type != "Explore" || !agent.Agent.Background || agent.Agent.Summary != "found it" {
		t.Fatalf("agent item: %#v", agent)
	}
	if sub == nil || sub.Text != "sub says hi" {
		t.Fatalf("subagent text: %#v", sub)
	}
}

func TestLoopStopsWhenNothingLeft(t *testing.T) {
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var notes []Notice
	m.OnNotice = func(n Notice) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "hello", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	// The fake agent never calls a tool, so the loop stops after loopQuietMax quiet turns.
	got, items := waitFor(t, m, info.ID, "loop stop", func(i Info, _ []Item) bool { return !i.Loop && i.LoopNote != "" })
	n := 0
	for _, it := range items {
		if it.Kind == KindUser && strings.HasPrefix(it.Text, "continue") {
			n++
		}
	}
	if n != loopQuietMax-1 || !strings.Contains(got.LoopNote, "did no work") {
		t.Fatalf("continues %d, note %q", n, got.LoopNote)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || notes[0].Kind != NoticeLoop {
		t.Fatalf("notices: %#v", notes)
	}
}

func TestLoopDoneMarkerAndReply(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: dir, Prompt: "finish it", Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := waitFor(t, m, info.ID, "done reply", func(i Info, _ []Item) bool { return !i.Loop && i.LoopNote != "" })
	if !strings.Contains(got.LoopNote, "Nothing left") {
		t.Fatalf("note %q", got.LoopNote)
	}
	// The marker file stops the loop too, and is removed.
	if err := os.WriteFile(filepath.Join(dir, LoopDoneFile), []byte("shipped v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loop := true
	if _, err := m.Configure(info.ID, ConfigRequest{Loop: &loop}); err != nil {
		t.Fatal(err)
	}
	got, _ = waitFor(t, m, info.ID, "marker", func(i Info, _ []Item) bool { return !i.Loop && strings.Contains(i.LoopNote, "shipped v2") })
	if _, err := os.Stat(filepath.Join(dir, LoopDoneFile)); !os.IsNotExist(err) {
		t.Fatal("marker kept")
	}
}

func TestFailoverAtLimit(t *testing.T) {
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var notes []Notice
	m.OnNotice = func(n Notice) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	if err := m.SaveSettings(Settings{Failover: []Target{{Provider: "fake-acp"}, {Provider: "codex"}}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: dir, Prompt: "hit the limit", Loop: true, Failover: true})
	if err != nil {
		t.Fatal(err)
	}
	old, _ := waitFor(t, m, info.ID, "failover", func(i Info, _ []Item) bool { return i.Next != "" })
	if old.Loop || old.Live {
		t.Fatalf("old chat still running: %#v", old)
	}
	next, items := waitFor(t, m, old.Next, "next chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "Covey failover") && i.Status != StatusStarting
	})
	if next.Provider != "codex" || next.From != info.ID || next.Cwd != dir || !next.Loop || !next.Failover {
		t.Fatalf("next: %#v", next)
	}
	if !findText(items, KindUser, "Covey failover") {
		t.Fatalf("no handoff prompt: %#v", items)
	}
	mu.Lock()
	found := false
	for _, n := range notes {
		found = found || n.Kind == NoticeFailover
	}
	mu.Unlock()
	if !found {
		t.Fatal("no failover notice")
	}
	stop := false
	_, _ = m.Configure(next.ID, ConfigRequest{Loop: &stop})
	_ = m.Stop(next.ID)
}

func TestUnattendedQuestion(t *testing.T) {
	m, _ := newTestManager(t)
	un := ModeUnattended
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "ask me", Interaction: un})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "auto answer", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindNotice, "Covey answered")
	})
	for _, it := range items {
		if it.Request != nil && (it.Request.State != "answered" || !strings.HasPrefix(it.Request.Answer, "Red")) {
			t.Fatalf("request: %#v", it.Request)
		}
	}
	_ = time.Second
}

func TestDeviceModeLivesInSettings(t *testing.T) {
	m, _ := newTestManager(t)
	if mode, src := m.DeviceMode(); mode != ModeUnattended || src != "default" {
		t.Fatalf("nothing set: %s %s", mode, src)
	}
	if err := m.SetDeviceMode(ModeAttended); err != nil {
		t.Fatal(err)
	}
	if mode, src := m.DeviceMode(); mode != ModeAttended || src != "settings" {
		t.Fatalf("mode %s %s", mode, src)
	}
	if _, err := os.Stat(m.modeFile()); !os.IsNotExist(err) {
		t.Fatal("~/.agent-mode must not be written any more")
	}
	if err := m.SetDeviceMode("sometimes"); err == nil {
		t.Fatal("bad mode accepted")
	}
}

func TestLegacyModeFileIsImportedOnce(t *testing.T) {
	m, _ := newTestManager(t)
	if err := os.WriteFile(m.modeFile(), []byte("attended\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.modeAt = time.Time{}
	if mode, src := m.DeviceMode(); mode != ModeAttended || src != "file" {
		t.Fatalf("legacy file not read: %s %s", mode, src)
	}
	m.importModeFile()
	if _, err := os.Stat(m.modeFile()); !os.IsNotExist(err) {
		t.Fatal("the legacy file stays")
	}
	if mode, src := m.DeviceMode(); mode != ModeAttended || src != "settings" {
		t.Fatalf("not imported: %s %s", mode, src)
	}
	backups, _ := filepath.Glob(filepath.Join(m.hubPlaces().home, ".afzl-covey", ".rollback", "agent-mode-*", ".agent-mode"))
	if len(backups) != 1 {
		t.Fatalf("backup: %v", backups)
	}
}

func TestSlashCommand(t *testing.T) {
	for in, want := range map[string]string{"/compact": "compact", "/review main": "review", "hello": "", "//x": "", "/a/b": ""} {
		name, _, ok := slashCommand(in)
		if (want == "") == ok || name != want {
			t.Errorf("%q: %q %v", in, name, ok)
		}
	}
}

func TestPlanFallbackAndReturn(t *testing.T) {
	m, _ := newTestManager(t)
	now := time.Now().Unix()
	m.quotaMu.Lock()
	m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: now, Limits: []Limit{{Window: "5h", UsedPercent: 100}}}
	m.quotaMu.Unlock()
	plan := &Plan{Targets: []Target{{Provider: "fake-acp"}, {Provider: "codex"}}, Fallback: &Target{Provider: "claude"}}
	info, err := m.Create(CreateRequest{Cwd: t.TempDir(), Prompt: "hit the limit", Loop: true, Plan: plan,
		Interaction: ModeUnattended, Mode: CoveyYOLO})
	if err != nil {
		t.Fatal(err)
	}
	if info.Provider != "fake-acp" || info.Plan == nil || !info.Failover {
		t.Fatalf("start: %#v", info)
	}
	old, _ := waitFor(t, m, info.ID, "failover", func(i Info, _ []Item) bool { return i.Next != "" })
	fb, items := waitFor(t, m, old.Next, "fallback chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "Covey failover") && i.Status != StatusStarting
	})
	if fb.Provider != "claude" || fb.Plan == nil {
		t.Fatalf("expected the fallback, got %s (%v)", fb.Provider, items)
	}
	os, _ := m.Get(old.ID)
	if !findText(os.Events(context.Background(), 0, 0).Items, KindNotice, "unmetered fallback") {
		t.Fatal("no fallback notice")
	}
	// Codex has quota again: the next turn boundary moves the work back to it.
	m.quotaMu.Lock()
	m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "5h", UsedPercent: 3}}}
	m.quotaMu.Unlock()
	back, _ := waitForIn(t, m, fb.ID, "return", 20*time.Second, func(i Info, _ []Item) bool { return i.Next != "" })
	next, _ := waitFor(t, m, back.Next, "codex chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "has quota again")
	})
	if next.Provider != "codex" {
		t.Fatalf("moved back to %s", next.Provider)
	}
	stop := false
	_, _ = m.Configure(next.ID, ConfigRequest{Loop: &stop})
	_ = m.Stop(next.ID)
}

func TestPlanReturnOnOwnerMessage(t *testing.T) {
	m, _ := newTestManager(t)
	m.quotaMu.Lock()
	m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "week", UsedPercent: 100, ResetsAt: time.Now().Add(time.Hour).Unix()}}}
	m.quotaMu.Unlock()
	plan := &Plan{Targets: []Target{{Provider: "codex"}}, Fallback: &Target{Provider: "claude"}}
	info, err := m.Create(CreateRequest{Cwd: t.TempDir(), Prompt: "hello", Plan: plan, Interaction: ModeUnattended, Mode: CoveyYOLO})
	if err != nil {
		t.Fatal(err)
	}
	if info.Provider != "claude" {
		t.Fatalf("every metered agent is full, so the chat starts on the fallback, got %s", info.Provider)
	}
	// The first turn has ended (not just the idle state before it starts), so the quota change
	// below cannot reach the first message.
	fb, _ := waitFor(t, m, info.ID, "first turn", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "Done with Bash")
	})
	// Without loop mode the work stays put until the owner's next message, which then goes to
	// the metered agent that has quota again.
	m.quotaMu.Lock()
	m.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "week", UsedPercent: 20}}}
	m.quotaMu.Unlock()
	if err := m.Prompt(fb.ID, "next step please"); err != nil {
		t.Fatal(err)
	}
	back, _ := waitFor(t, m, fb.ID, "return", func(i Info, _ []Item) bool { return i.Next != "" })
	next, _ := waitFor(t, m, back.Next, "codex chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "next step please") && findText(items, KindUser, "has quota again")
	})
	if next.Provider != "codex" || next.Plan == nil {
		t.Fatalf("moved to %s", next.Provider)
	}
	_ = m.Stop(next.ID)
}

func TestLimitFullAfterReset(t *testing.T) {
	past, future := time.Now().Add(-time.Minute).Unix(), time.Now().Add(time.Hour).Unix()
	if _, full := limitFull([]Limit{{Window: "5h", UsedPercent: 100, ResetsAt: past}}); full {
		t.Fatal("a window whose reset passed is not full")
	}
	if _, full := limitFull([]Limit{{Window: "5h", UsedPercent: 100, ResetsAt: future}}); !full {
		t.Fatal("a full window before its reset is full")
	}
	if _, full := limitFull([]Limit{{Window: "week", UsedPercent: 99.5}}); !full {
		t.Fatal("a full window without a reset time is full")
	}
}

func TestPlanRejectsDuplicates(t *testing.T) {
	m, _ := newTestManager(t)
	_, err := m.Create(CreateRequest{Cwd: t.TempDir(), Plan: &Plan{Targets: []Target{{Provider: "codex"}}, Fallback: &Target{Provider: "codex"}}})
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("a fallback that is also metered: %v", err)
	}
}

func TestRetryAfterServiceError(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{100 * time.Millisecond}
	t.Cleanup(func() { retryDelays = old })
	for _, e := range []string{"API Error: Repeated 529 Overloaded errors. The API is at capacity",
		"API Error: 424 The model connection was interrupted. Retry the turn to continue.",
		"stream disconnected before completion: error sending request"} {
		if !isTransientError(e) {
			t.Fatalf("not retried: %s", e)
		}
	}
	if isTransientError("You've hit your usage limit") || isTransientError("[Request interrupted by user]") || isTransientError("API Error: 400 invalid_request_error") {
		t.Fatal("transient error classification")
	}
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "overload please"})
	if err != nil {
		t.Fatal(err)
	}
	// The retry sends "continue", which the fake answers normally.
	_, items := waitFor(t, m, info.ID, "retry", func(i Info, items []Item) bool {
		return findText(items, KindUser, "continue") && findText(items, KindText, "Hello world") && i.Status == StatusIdle
	})
	if !findText(items, KindNotice, "try 1 of 1") {
		t.Fatalf("no retry notice: %v", items)
	}
	// With the retries used up the owner is told instead of a silent stop.
	retryDelays = nil
	if err := m.Prompt(info.ID, "overload again"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "given up", func(i Info, items []Item) bool {
		return findText(items, KindNotice, "Send a message to try again") && i.Status == StatusIdle
	})
}

func TestYOLOForOtherAgent(t *testing.T) {
	m, _ := newTestManager(t)
	codex, _ := m.provider("codex")
	claude, _ := m.provider("claude")
	acp, _ := m.provider("fake-acp")
	if got := m.yoloFor(codex, "bypassPermissions"); got != "yolo" {
		t.Fatalf("Claude's YOLO on Codex: %q", got)
	}
	if got := m.yoloFor(claude, "yolo"); got != "bypassPermissions" {
		t.Fatalf("Codex's YOLO on Claude: %q", got)
	}
	if got := m.yoloFor(acp, "bypassPermissions"); got != firstNonEmpty(acp.YOLO, CoveyYOLO) {
		t.Fatalf("on an agent without its own YOLO: %q", got)
	}
	if got := m.yoloFor(codex, "plan"); got != "plan" {
		t.Fatalf("other modes stay: %q", got)
	}
}

func TestSmokeCheck(t *testing.T) {
	m, _ := newTestManager(t)
	if r := m.RunSmoke(context.Background(), "fake-acp"); !r.OK || r.Skipped {
		t.Fatalf("the fake agent passes: %#v", r)
	}
	// An agent out of quota is not a broken protocol: the check is skipped, not failed, and
	// ends at once instead of waiting out its four minutes.
	exe, _ := os.Executable()
	b, _ := os.ReadFile(CustomProvidersFile(m.State))
	var prov []Provider
	_ = json.Unmarshal(b, &prov)
	prov = append(prov, Provider{ID: "fake-out", Name: "Fake out", Protocol: ProtoACP, Command: []string{exe},
		Env: map[string]string{"AGENTCHAT_FAKE": "acp", "AGENTCHAT_FAKE_OUT": "1"}})
	b, _ = json.Marshal(prov)
	if err := os.WriteFile(CustomProvidersFile(m.State), b, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	r := m.RunSmoke(context.Background(), "fake-out")
	if r.OK || !r.Skipped || time.Since(start) > time.Minute {
		t.Fatalf("out of quota: %#v after %s", r, time.Since(start))
	}
}

func TestFailoverWhenAccountCannotSignIn(t *testing.T) {
	m, _ := newTestManager(t)
	var mu sync.Mutex
	var notes []Notice
	m.OnNotice = func(n Notice) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	if err := m.SaveSettings(Settings{Failover: []Target{{Provider: "fake-acp"}, {Provider: "codex"}}}); err != nil {
		t.Fatal(err)
	}
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "unverified account", Failover: true})
	if err != nil {
		t.Fatal(err)
	}
	old, items := waitFor(t, m, info.ID, "failover", func(i Info, _ []Item) bool { return i.Next != "" })
	if !findText(items, KindError, "not eligible to run Fake ACP") || !signInError(lastError(items)) {
		t.Fatalf("no sign-in error: %#v", items)
	}
	next, items := waitFor(t, m, old.Next, "next chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "could not sign in") && i.Status != StatusStarting
	})
	if next.Provider != "codex" {
		t.Fatalf("next: %#v", next)
	}
	mu.Lock()
	found := false
	for _, n := range notes {
		found = found || (n.Kind == NoticeFailover && strings.Contains(n.Title, "cannot sign in"))
	}
	mu.Unlock()
	if !found {
		t.Fatalf("no failover notice: %+v", notes)
	}
	_ = m.Stop(next.ID)

	// Without failover the error stays in the chat.
	info, err = m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "unverified account"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "sign-in error", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindError, "Verification Required")
	})
}

func TestSwitchSignInInPlaceAndAgentInGroup(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: dir, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	info, _ = waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusWaiting && i.NativeID != "" })
	// A Covey sign-in of the same agent shares its transcripts: the chat switches in place.
	signin := m.signinDir("claude", "work")
	if err := os.MkdirAll(signin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(signin, ".credentials.json"), []byte(`{"x":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	same, err := m.Configure(info.ID, ConfigRequest{Switch: &Target{Provider: "claude", Account: "work"}})
	if err != nil {
		t.Fatal(err)
	}
	if same.ID != info.ID || same.Account != "work" || same.Next != "" || same.NativeID != info.NativeID || same.Live {
		t.Fatalf("in place: %#v", same)
	}
	// A plan set later turns failover on; another agent takes over in a linked chat.
	pl := &Plan{Targets: []Target{{Provider: "claude", Account: "work"}, {Provider: "codex"}}}
	withPlan, err := m.Configure(info.ID, ConfigRequest{Plan: pl})
	if err != nil {
		t.Fatal(err)
	}
	if withPlan.Plan == nil || len(withPlan.Plan.Targets) != 2 || !withPlan.Failover {
		t.Fatalf("plan: %#v", withPlan)
	}
	if _, err := m.Configure(info.ID, ConfigRequest{Plan: &Plan{Targets: []Target{{Provider: "codex"}, {Provider: "codex"}}}}); err == nil {
		t.Fatal("duplicate plan accepted")
	}
	next, err := m.Configure(info.ID, ConfigRequest{Switch: &Target{Provider: "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == info.ID || next.Provider != "codex" || next.From != info.ID || next.Plan == nil {
		t.Fatalf("handoff: %#v", next)
	}
	old, _ := m.Get(info.ID)
	if old.Info().Next != next.ID {
		t.Fatalf("old chat not linked: %#v", old.Info())
	}
	if _, err := m.Configure(info.ID, ConfigRequest{Switch: &Target{Provider: "claude"}}); err == nil {
		t.Fatal("a moved chat switched again")
	}
	waitFor(t, m, next.ID, "next chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "Covey handoff") && i.Status != StatusStarting
	})
	_ = m.Stop(next.ID)
}

// Saving a plan without the sign-in the chat runs on moves the chat off it at once.
func TestPlanWithoutTheRunningSigninMovesTheChat(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	info, _ = waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusWaiting && i.NativeID != "" })
	// A plan that keeps the running sign-in only reorders: the chat stays.
	kept, err := m.Configure(info.ID, ConfigRequest{Plan: &Plan{Targets: []Target{{Provider: "claude"}, {Provider: "codex"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if kept.ID != info.ID || kept.Next != "" {
		t.Fatalf("plan with the running sign-in moved the chat: %#v", kept)
	}
	next, err := m.Configure(info.ID, ConfigRequest{Plan: &Plan{Targets: []Target{{Provider: "codex"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == info.ID || next.Provider != "codex" || next.From != info.ID {
		t.Fatalf("unticked running sign-in: chat not moved: %#v", next)
	}
	old, _ := m.Get(info.ID)
	if old.Info().Next != next.ID {
		t.Fatalf("old chat not linked: %#v", old.Info())
	}
	waitFor(t, m, next.ID, "next chat", func(i Info, items []Item) bool {
		return findText(items, KindUser, "Covey handoff") && i.Status != StatusStarting
	})
	_ = m.Stop(next.ID)
}

// Saving the sign-ins sheet sends loop mode with the plan. While the move reads the ticked
// sign-ins' quotas, loop mode must not send "continue" to the sign-in the owner just unticked.
func TestPlanMoveDoesNotContinueTheUntickedSignin(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusWaiting && i.NativeID != "" })
	// The owner stopped the chat to change its sign-ins.
	if err := m.Stop(info.ID); err != nil {
		t.Fatal(err)
	}
	info, _ = waitFor(t, m, info.ID, "stopped", func(i Info, _ []Item) bool { return !i.busy() && i.Status != StatusStarting })
	// Hold the quota read of the ticked sign-in longer than loop mode's idle delay.
	key := accountKey("codex", "")
	hold := make(chan struct{})
	m.quotaMu.Lock()
	m.quotaFlight[key] = hold
	m.quotaMu.Unlock()
	go func() {
		time.Sleep(3 * time.Second)
		m.quotaMu.Lock()
		delete(m.quotaFlight, key)
		m.quotaMu.Unlock()
		close(hold)
	}()
	loop := true
	next, err := m.Configure(info.ID, ConfigRequest{Plan: &Plan{Targets: []Target{{Provider: "codex"}}}, Loop: &loop})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == info.ID || next.Provider != "codex" || !next.Loop {
		t.Fatalf("chat not moved with loop mode: %#v", next)
	}
	old, _ := m.Get(info.ID)
	ev := old.Events(context.Background(), 0, 0)
	users := 0
	for _, it := range ev.Items {
		if it.Kind == KindUser {
			users++
		}
	}
	if users != 1 || ev.Info.Loop {
		t.Fatalf("unticked sign-in got loop messages (%d user items, loop %v)", users, ev.Info.Loop)
	}
	_ = m.Stop(next.ID)
}

// A smoke check skipped because the login is out of quota waits for the reset the agent named.
func TestLimitResetAt(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	qwen := "Quota exhausted: Your token-plan 1-month quota has been exhausted. The quota will reset at 12-20 16:00:00 UTC."
	if got, want := limitResetAt(qwen, now), time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC).Unix(); got != want {
		t.Fatalf("qwen reset: %v, want %v", time.Unix(got, 0).UTC(), time.Unix(want, 0).UTC())
	}
	// A date without a year that already passed is next year's.
	if got, want := limitResetAt("quota resets at 01-02 03:04 UTC", now), time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC).Unix(); got != want {
		t.Fatalf("next-year reset: %v", time.Unix(got, 0).UTC())
	}
	if got := limitResetAt("You've hit your 5-hour limit", now); got != 0 {
		t.Fatalf("no reset named, got %d", got)
	}
}

func TestNonLoopEnrolledSigninsAutoSwitchAndWaitForQuota(t *testing.T) {
	// 1. With Loop mode OFF and 2 enrolled sign-ins in Plan, hitting a usage limit switches
	// automatically to the second enrolled sign-in and continues.
	m, _ := newTestManager(t)
	plan := &Plan{Targets: []Target{{Provider: "claude"}, {Provider: "codex"}}}
	info, err := m.Create(CreateRequest{
		Provider: "claude",
		Cwd:      t.TempDir(),
		Prompt:   "hello",
		Loop:     false,
		Plan:     plan,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusWaiting && i.NativeID != "" })
	s, err := m.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.afterTurn(s, "You've hit your 5-hour usage limit")
	switched := s.Info().Next
	if switched == "" {
		t.Fatalf("expected non-loop chat with 2 enrolled sign-ins to auto-switch on limit, got %#v", s.Info())
	}
	next, err := m.Get(switched)
	if err != nil {
		t.Fatal(err)
	}
	if next.Info().Provider != "codex" || next.Info().Loop {
		t.Fatalf("expected switched non-loop chat on codex, got %#v", next.Info())
	}
	_ = m.Stop(switched)

	// 2. When ALL enrolled sign-ins are at their limit with Loop mode OFF, Covey waits for
	// quota refresh and quotaTick automatically resumes on the first sign-in with quota again.
	m2, _ := newTestManager(t)
	info2, err := m2.Create(CreateRequest{
		Provider: "claude",
		Cwd:      t.TempDir(),
		Prompt:   "hello",
		Loop:     false,
		Plan:     plan,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m2, info2.ID, "first turn", func(i Info, _ []Item) bool { return i.Status == StatusWaiting && i.NativeID != "" })
	_ = m2.Stop(info2.ID)
	waitFor(t, m2, info2.ID, "stopped", func(i Info, _ []Item) bool { return !i.busy() && i.Status != StatusStarting })
	now := time.Now().Unix()
	m2.quotaMu.Lock()
	m2.quotas[accountKey("claude", "")] = Quota{Provider: "claude", Updated: now, Limits: []Limit{{Window: "5h", UsedPercent: 100, ResetsAt: now + 3600}}}
	m2.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: now, Limits: []Limit{{Window: "5h", UsedPercent: 100, ResetsAt: now + 3600}}}
	m2.quotaMu.Unlock()
	s2, _ := m2.Get(info2.ID)
	m2.afterTurn(s2, "You've hit your 5-hour usage limit")
	if s2.Info().QuotaWait == 0 {
		t.Fatalf("expected non-loop chat with full enrolled sign-ins to wait for quota, got %#v", s2.Info())
	}
	// Once codex quota refreshes, quotaTick switches automatically even though Loop is false.
	m2.quotaMu.Lock()
	m2.quotas[accountKey("codex", "")] = Quota{Provider: "codex", Updated: time.Now().Unix(), Limits: []Limit{{Window: "5h", UsedPercent: 10, ResetsAt: now + 3600}}}
	m2.quotaMu.Unlock()
	m2.quotaTick()
	if s2.Info().Next == "" {
		t.Fatalf("expected quotaTick to resume non-loop chat on freed sign-in, got %#v", s2.Info())
	}
	next2, err := m2.Get(s2.Info().Next)
	if err != nil {
		t.Fatal(err)
	}
	if next2.Info().Provider != "codex" {
		t.Fatalf("expected resumed chat on codex, got %#v", next2.Info())
	}
	_ = m2.Stop(next2.Info().ID)
}

// The 424 on rok (2026-12-18): the agent's process ended after the error, so the chat was
// sleeping when the retry came due and nothing was sent for an hour. The retry resumes it.
func TestRetryResumesAnAgentThatExited(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{2 * time.Second}
	t.Cleanup(func() { retryDelays = old })
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "overload please"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "retry scheduled", func(i Info, _ []Item) bool { return i.Retrying == 1 })
	s, _ := m.Get(info.ID)
	s.stopDriver()
	if i := s.Info(); i.Status != StatusSleeping || i.Retrying != 1 {
		t.Fatalf("after the process ended: %s, retrying %d", i.Status, i.Retrying)
	}
	waitFor(t, m, info.ID, "retry sent", func(i Info, items []Item) bool {
		return findText(items, KindUser, "continue") && findText(items, KindText, "Hello world") && i.Status == StatusIdle
	})
}

// A retry waiting when Covey's agent restarts (an update) is sent by the next agent when due,
// once: the stopping agent's timer sends nothing.
func TestRetryGoesOnAfterCoveyRestarts(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{1500 * time.Millisecond}
	t.Cleanup(func() { retryDelays = old })
	m, state := newTestManager(t)
	m1, stop1 := startTestManager(state, m.Launcher)
	t.Cleanup(stop1)
	info, err := m1.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "overload please"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m1, info.ID, "retry scheduled", func(i Info, _ []Item) bool { return i.Retrying == 1 })
	stop1()
	m2, stop2 := startTestManager(state, m.Launcher)
	t.Cleanup(stop2)
	_, items := waitFor(t, m2, info.ID, "retry sent after the restart", func(i Info, items []Item) bool {
		return findText(items, KindUser, "continue") && findText(items, KindText, "Hello world") && i.Status == StatusIdle
	})
	time.Sleep(2 * time.Second) // m1's timer is due now too
	_, items = waitFor(t, m2, info.ID, "settled", func(Info, []Item) bool { return true })
	n := 0
	for _, it := range items {
		if it.Kind == KindUser && it.Text == "continue" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d continues: %v", n, items)
	}
}
