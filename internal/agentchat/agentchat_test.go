package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTestManager returns a manager whose claude, codex and "fake-acp" providers are fake agents.
func newTestManager(t *testing.T, pathPrefix ...string) (*Manager, string) {
	t.Helper()
	state := t.TempDir()
	exe, _ := os.Executable()
	prov := []Provider{
		{ID: "fake-acp", Name: "Fake ACP", Protocol: ProtoACP, Command: []string{exe}, Env: map[string]string{"AGENTCHAT_FAKE": "acp"}},
		{ID: "codex", Name: "Codex", Protocol: ProtoCodex, Command: []string{exe}, Env: map[string]string{"AGENTCHAT_FAKE": "codex"}, Terminal: []string{"codex", "resume", "{id}"}, YOLO: "yolo"},
		{ID: "claude", Name: "Claude Code", Protocol: ProtoClaude, Command: []string{exe}, Env: map[string]string{"AGENTCHAT_FAKE": "claude"}, Terminal: []string{"claude", "--resume", "{id}"}, YOLO: "bypassPermissions"},
	}
	b, _ := json.Marshal(prov)
	if err := os.MkdirAll(filepath.Dir(CustomProvidersFile(state)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	path := strings.Join(append(pathPrefix, "/usr/bin", "/bin"), ":")
	l := &Launcher{Env: func() []string { return []string{"PATH=" + path, "HOME=" + home} }}
	m, stop := startTestManager(state, l)
	t.Cleanup(stop)
	return m, state
}

// startTestManager runs a manager on state until stop, which waits for Run and its readers to end.
func startTestManager(state string, l *Launcher) (*Manager, func()) {
	m := NewManager(state, l)
	m.NoKeeper = true
	m.loopQuietDelay = 50 * time.Millisecond
	m.loopResumeDelay = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	var once sync.Once
	return m, func() { once.Do(func() { cancel(); <-done; m.readers.Wait() }) }
}

func waitFor(t *testing.T, m *Manager, id string, what string, cond func(Info, []Item) bool) (Info, []Item) {
	t.Helper()
	return waitForIn(t, m, id, what, 10*time.Second, cond)
}

func waitForIn(t *testing.T, m *Manager, id string, what string, limit time.Duration, cond func(Info, []Item) bool) (Info, []Item) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		s, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		ev := s.Events(context.Background(), 0, 0)
		if cond(*ev.Info, ev.Items) {
			return *ev.Info, ev.Items
		}
		time.Sleep(20 * time.Millisecond)
	}
	s, _ := m.Get(id)
	ev := s.Events(context.Background(), 0, 0)
	b, _ := json.MarshalIndent(ev, "", " ")
	t.Fatalf("timed out waiting for %s:\n%s", what, b)
	return Info{}, nil
}

func openRequest(items []Item) *Item {
	for i := range items {
		if items[i].Request != nil && items[i].Request.State == "open" {
			return &items[i]
		}
	}
	return nil
}

func findText(items []Item, kind, text string) bool {
	for _, it := range items {
		if it.Kind == kind && strings.Contains(it.Text, text) {
			return true
		}
	}
	return false
}

func TestACPChatPermissionAndJournal(t *testing.T) {
	m, state := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Prompt: "please edit a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "permission", func(i Info, items []Item) bool { return i.Status == StatusWaiting && openRequest(items) != nil })
	req := openRequest(items)
	if len(req.Request.Choices) != 2 || req.Request.Choices[0].Kind != "allow" || req.Request.Choices[1].Kind != "deny" {
		t.Fatalf("choices: %+v", req.Request.Choices)
	}
	if req.Request.Title != "Edit a.txt" || len(req.Request.Diffs) != 1 || req.Request.Diffs[0].Added != 1 {
		t.Fatalf("request: %+v\nitems: %+v", req.Request, items)
	}
	if !findText(items, KindText, "Hello world") || !findText(items, KindThought, "pondering") {
		t.Fatalf("streamed text missing: %+v", items)
	}
	if err := m.Answer(info.ID, Answer{Request: req.ID, Choice: "yes"}); err != nil {
		t.Fatal(err)
	}
	got, items := waitFor(t, m, info.ID, "idle", func(i Info, items []Item) bool { return i.Status == StatusIdle })
	var tool *Tool
	for _, it := range items {
		if it.Tool != nil {
			tool = it.Tool
		}
	}
	if tool == nil || tool.Status != "done" || tool.Output != "edited" {
		t.Fatalf("tool: %+v", tool)
	}
	if got.NativeID != "acp-session-1" || got.Model != "m1" || len(got.Models) != 2 {
		t.Fatalf("info: %+v", got)
	}
	// The agent has no YOLO mode, so Covey offers its own.
	if got.Modes[len(got.Modes)-1].ID != CoveyYOLO {
		t.Fatalf("modes: %+v", got.Modes)
	}
	// Answering twice is refused.
	if err := m.Answer(info.ID, Answer{Request: req.ID, Choice: "yes"}); err == nil {
		t.Fatal("second answer accepted")
	}
	// A reloaded manager has the journal, asleep.
	m.flush()
	m2 := NewManager(state, m.Launcher)
	s2, err := m2.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	ev := s2.Events(context.Background(), 0, 0)
	if ev.Info.Status != StatusSleeping || !findText(ev.Items, KindText, "Hello world") || !findText(ev.Items, KindUser, "please edit") {
		t.Fatalf("reloaded: %+v", ev)
	}
}

func TestCoveyYOLOApprovesPermissions(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Mode: CoveyYOLO, Prompt: "edit please"})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "idle after auto-approval", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Tool != nil && it.Tool.Status == "done" {
				return i.Status == StatusIdle
			}
		}
		return false
	})
	for _, it := range items {
		if it.Request != nil && it.Request.State != "answered" {
			t.Fatalf("request not auto-answered: %+v", it.Request)
		}
	}
}

// The agent's own YOLO approves without asking while the owner is attended too: Claude Code
// still sends some commands for permission under bypassPermissions (owner rule 2026-12-18).
func TestNativeYOLOApprovesWhileAttended(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Mode: "bypassPermissions",
		Prompt: "run it", Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "auto-approved", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Request != nil && it.Request.Kind == RequestPermission {
				return it.Request.State == "answered"
			}
		}
		return false
	})
	for _, it := range items {
		if it.Request != nil && it.Request.Kind == RequestPermission && it.Request.State != "answered" {
			t.Fatalf("YOLO asked the owner: %+v", it.Request)
		}
	}
}

// New chat offers Covey's YOLO before an ACP agent has reported its modes. When the
// agent then reports its own YOLO mode (Qwen, Gemini, Claude ACP), the chat switches to it.
func TestACPNewChatYOLOSelectsNativeMode(t *testing.T) {
	m, state := newTestManager(t)
	list, _ := loadProviders(state)
	var custom []Provider
	for _, p := range list {
		if p.ID == "fake-acp" {
			p.ID, p.Name, p.YOLO = "fake-acp-yolo", "Fake ACP with YOLO", "auto"
			custom = append(custom, p)
		}
	}
	raw, _ := os.ReadFile(CustomProvidersFile(state))
	var existing []Provider
	_ = json.Unmarshal(raw, &existing)
	b, _ := json.Marshal(append(existing, custom...))
	if err := os.WriteFile(CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if modes := m.providerModes()["fake-acp-yolo"]; len(modes) == 0 || modes[len(modes)-1].ID != CoveyYOLO {
		t.Fatalf("New chat modes before the first chat: %+v", modes)
	}
	info, err := m.Create(CreateRequest{Provider: "fake-acp-yolo", Cwd: t.TempDir(), Mode: CoveyYOLO, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := waitFor(t, m, info.ID, "native YOLO mode", func(i Info, items []Item) bool { return i.Mode == "auto" })
	if got.Mode != "auto" {
		t.Fatalf("mode: %q", got.Mode)
	}
}

func TestACPResumeImportsHistoryAndConfig(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Resume: "acp-old"})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "imported history", func(i Info, items []Item) bool { return i.Status == StatusIdle && len(items) >= 2 })
	if !findText(items, KindUser, "old question") || !findText(items, KindText, "old answer") {
		t.Fatalf("history: %+v", items)
	}
	for _, it := range items {
		if it.Streaming {
			t.Fatalf("replayed item still streaming: %+v", it)
		}
	}
	got, err := m.Configure(info.ID, ConfigRequest{Mode: ptr("auto")})
	if err != nil || got.Mode != "auto" {
		t.Fatalf("configure: %+v %v", got, err)
	}
	res := m.History("fake-acp", true)
	if len(res.Entries) != 1 || res.Entries[0].NativeID != "acp-old" || res.Entries[0].Chat != info.ID {
		t.Fatalf("history: %+v", res)
	}
}

func TestResumeWithOpeningMessageKeepsEarlierHistory(t *testing.T) {
	for _, tc := range []struct {
		provider, native, earlier, prompt, reply string
	}{
		{"fake-acp", "acp-old", "old question", "Reply with exactly: resumed", "resumed"},
		{"codex", "thread-1", "earlier", "Continue from the earlier turn", "full access now"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			m, _ := newTestManager(t)
			info, err := m.Create(CreateRequest{
				Provider: tc.provider, Cwd: t.TempDir(), Resume: tc.native, Mode: CoveyYOLO, Prompt: tc.prompt,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, items := waitFor(t, m, info.ID, "resumed turn", func(i Info, items []Item) bool {
				return i.Status == StatusIdle && findText(items, KindText, tc.reply)
			})
			var messages []string
			for _, it := range items {
				if it.Kind == KindUser {
					messages = append(messages, it.Text)
				}
			}
			if len(messages) != 2 || messages[0] != tc.earlier || messages[1] != tc.prompt {
				t.Fatalf("expected the earlier message followed by the opening message: %q", messages)
			}
			s, err := m.Get(info.ID)
			if err != nil {
				t.Fatal(err)
			}
			if ev := s.Events(context.Background(), 1, 0); !ev.Reset {
				t.Fatal("a client that saw the opening message needs the reordered timeline")
			}
		})
	}
}

func ptr(s string) *string { return &s }

func TestCodexChatApprovalAndLimits(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Prompt: "list files"})
	if err != nil {
		t.Fatal(err)
	}
	got, items := waitFor(t, m, info.ID, "approval", func(i Info, items []Item) bool { return openRequest(items) != nil })
	if got.Model != "gpt-x" || got.Effort != "medium" || got.Mode != "auto" || got.NativeID != "thread-1" {
		t.Fatalf("info: %+v", got)
	}
	if strings.Join(got.Terminal, " ") != "codex resume thread-1" {
		t.Fatalf("terminal: %v", got.Terminal)
	}
	if !findText(items, KindText, "Sure, running it.") {
		t.Fatalf("text: %+v", items)
	}
	req := openRequest(items)
	if err := m.Answer(info.ID, Answer{Request: req.ID, Choice: "accept"}); err != nil {
		t.Fatal(err)
	}
	got, items = waitFor(t, m, info.ID, "turn end", func(i Info, items []Item) bool { return i.Status == StatusIdle && len(i.Limits) > 0 })
	if got.Limits[0].Window != "5h" || got.Limits[0].UsedPercent != 41 {
		t.Fatalf("limits: %+v", got.Limits)
	}
	ok := false
	for _, it := range items {
		if it.Tool != nil && it.Tool.Status == "done" && it.Tool.Input == "ls" && strings.Contains(it.Tool.Output, "file.txt") {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("command item: %+v", items)
	}
	q := m.Quotas(true)
	var cq *Quota
	for i := range q {
		if q[i].Provider == "codex" {
			cq = &q[i]
		}
	}
	if cq == nil || cq.Plan != "plus" || len(cq.Limits) != 2 || cq.Limits[1].Window != "week" {
		t.Fatalf("quota: %+v", q)
	}
	h := m.History("codex", true)
	if len(h.Entries) != 1 || h.Entries[0].Title != "fix the bug" || h.Entries[0].Updated != 1796000000000 {
		t.Fatalf("history: %+v", h)
	}
}

func TestClaudeQuestionPermissionAndUsage(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Prompt: "please ask me", Interaction: ModeAttended})
	if err != nil {
		t.Fatal(err)
	}
	got, items := waitFor(t, m, info.ID, "question", func(i Info, items []Item) bool { return openRequest(items) != nil })
	req := openRequest(items)
	if req.Request.Kind != "question" || req.Request.Title != "Which color?" || len(req.Request.Questions[0].Options) != 2 {
		t.Fatalf("question: %+v", req.Request)
	}
	if got.NativeID != "claude-sess-1" || len(got.Models) != 1 || got.Models[0].Efforts[1] != "high" {
		t.Fatalf("info: %+v", got)
	}
	if len(got.Limits) != 1 || got.Limits[0].Window != "5h" || got.Limits[0].UsedPercent != 30 {
		t.Fatalf("event limits: %+v", got.Limits)
	}
	n := 0
	for _, it := range items {
		if it.Kind == KindText && it.Text == "On it" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("streamed text shown %d times: %+v", n, items)
	}
	// The context gauge needs the window size while the first turn still runs: it used to
	// arrive only with the turn's result, so a long turn showed no "context used".
	waitFor(t, m, info.ID, "context window mid-turn", func(i Info, items []Item) bool {
		return openRequest(items) != nil && i.Usage != nil && i.Usage.ContextUsed > 0 && i.Usage.ContextSize == 1000000
	})
	if err := m.Answer(info.ID, Answer{Request: req.ID, Answers: map[string][]string{"0": {"Blue"}}}); err != nil {
		t.Fatal(err)
	}
	_, items = waitFor(t, m, info.ID, "idle", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "Done with")
	})
	answered := false
	for _, it := range items {
		if it.Request != nil && it.Request.State == "answered" && it.Request.Answer == "Blue" {
			answered = true
		}
	}
	if !answered {
		t.Fatalf("answer not recorded: %+v", items)
	}
	// After a turn Covey asks Claude Code where it compacts by itself (400k on a 1M model).
	waitFor(t, m, info.ID, "auto-compact point", func(i Info, _ []Item) bool {
		return i.Usage != nil && i.Usage.ContextCompactAt == 400000 && i.Usage.ContextSize == 1000000
	})

	// A permission, denied.
	if err := m.Prompt(info.ID, "run ls"); err != nil {
		t.Fatal(err)
	}
	_, items = waitFor(t, m, info.ID, "permission", func(i Info, items []Item) bool { return openRequest(items) != nil })
	req = openRequest(items)
	if req.Request.Kind != "permission" || req.Request.Detail != "ls" || req.Request.Choices[2].Kind != "deny" {
		t.Fatalf("permission: %+v", req.Request)
	}
	if err := m.Answer(info.ID, Answer{Request: req.ID, Choice: "deny"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "denied tool", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Tool != nil && it.Tool.Name == "Bash" && it.Tool.Output == "denied" {
				return i.Status == StatusIdle
			}
		}
		return false
	})

	q := m.Quotas(true)
	for _, x := range q {
		if x.Provider == "claude" {
			if x.Plan != "max" || len(x.Limits) != 2 || x.Limits[0].Window != "5h" || x.Limits[0].UsedPercent != 23 || x.Limits[0].ResetsAt == 0 {
				t.Fatalf("claude quota: %+v", x)
			}
			return
		}
	}
	t.Fatalf("no claude quota: %+v", q)
}

func TestEventsCoalesceDeltas(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x"})
	s.upsert(Item{ID: "a", Kind: KindUser, Text: "hi"})
	s.appendText("t", KindText, "Hel")
	seq := s.Info().Seq
	s.appendText("t", KindText, "lo")
	s.appendText("t", KindText, " there")
	ev := s.Events(context.Background(), seq, 0)
	if ev.Reset || len(ev.Items) != 0 || len(ev.Deltas) != 1 || ev.Deltas[0].Text != "lo there" {
		t.Fatalf("deltas: %+v", ev)
	}
	// A new item in the range is sent whole, with no delta for it.
	seq = ev.Seq
	s.appendText("u", KindText, "new")
	s.appendText("u", KindText, "er")
	ev = s.Events(context.Background(), seq, 0)
	if len(ev.Items) != 1 || ev.Items[0].Text != "newer" || len(ev.Deltas) != 0 {
		t.Fatalf("new item: %+v", ev)
	}
	// A fresh client gets everything.
	ev = s.Events(context.Background(), 0, 0)
	if !ev.Reset || len(ev.Items) != 3 || ev.Info == nil {
		t.Fatalf("reset: %+v", ev)
	}
	// Long-poll wakes on a change.
	done := make(chan Events)
	go func() { done <- s.Events(context.Background(), s.Info().Seq, 5*time.Second) }()
	time.Sleep(50 * time.Millisecond)
	s.appendText("u", KindText, "!")
	select {
	case ev := <-done:
		if len(ev.Deltas) != 1 || ev.Deltas[0].Text != "!" {
			t.Fatalf("woken: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("long poll did not wake")
	}
}

func TestParseLimitsShapes(t *testing.T) {
	l := parseLimits(json.RawMessage(`{"five_hour":{"utilization":12.5,"resets_at":"2026-12-10T20:00:00+00:00"},"seven_day":{"utilization":40,"resets_at":null},"extra":null}`))
	if len(l) != 2 || l[0].Window != "5h" || l[0].UsedPercent != 12.5 || l[0].ResetsAt == 0 || l[1].Window != "week" {
		t.Fatalf("usage: %+v", l)
	}
	l = parseLimits(json.RawMessage(`{"status":"allowed_warning","rateLimitType":"seven_day","utilization":0.8,"resetsAt":1797000000000}`))
	if len(l) != 1 || l[0].Window != "week" || l[0].UsedPercent != 80 || l[0].ResetsAt != 1797000000 {
		t.Fatalf("event: %+v", l)
	}
	// Claude Code 2.1.3xx: windows under unifiedWindows, fractions, no rateLimitType beside them.
	l = parseEventLimits(json.RawMessage(`{"status":"allowed","resetsAt":1797199800,"rateLimitType":"five_hour","overageStatus":"rejected","unifiedWindows":{"five_hour":{"utilization":0.38,"resetsAt":1797199800,"status":"allowed"},"seven_day":{"utilization":0.11,"resetsAt":1797199200,"status":"allowed"}}}`))
	if len(l) != 2 || l[0].Window != "5h" || l[0].UsedPercent != 38 || l[1].Window != "week" || int(l[1].UsedPercent+0.5) != 11 || l[1].ResetsAt != 1797199200 {
		t.Fatalf("unified windows: %+v", l)
	}
	if got := textLimits("Gemini 5-hour: 40% used\nWeekly quota 75% remaining\nnothing here"); len(got) != 2 || got[0].Window != "5h" || got[1].UsedPercent != 25 {
		t.Fatalf("text: %+v", got)
	}
	if windowName(300) != "5h" || windowName(10080) != "week" || windowName(43200) != "month" || windowName(120) != "2h" {
		t.Fatal("window names")
	}
}

func TestAPI(t *testing.T) {
	m, _ := newTestManager(t)
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	res, err := http.Get(srv.URL + Prefix)
	if err != nil {
		t.Fatal(err)
	}
	var ov struct {
		Providers []ProviderStatus `json:"providers"`
	}
	_ = json.NewDecoder(res.Body).Decode(&ov)
	res.Body.Close()
	found := false
	for _, p := range ov.Providers {
		if p.ID == "fake-acp" && p.Available && p.Custom {
			found = true
		}
		if p.ID == "gemini" && p.Available {
			t.Fatal("gemini should not be found on the test PATH")
		}
	}
	if !found {
		t.Fatalf("providers: %+v", ov.Providers)
	}
	for path, want := range map[string]int{
		Prefix + "/sessions/nope/events":       http.StatusNotFound,
		Prefix + "/dirs?path=/nonexistent-dir": http.StatusBadRequest,
	} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: %d, want %d", path, res.StatusCode, want)
		}
	}
	res, _ = http.Post(srv.URL+Prefix+"/sessions", "application/json", strings.NewReader(`{"provider":"gemini","cwd":"/"}`))
	var e struct{ Code string }
	_ = json.NewDecoder(res.Body).Decode(&e)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound || e.Code != "agent_not_installed" {
		t.Fatalf("missing agent: %d %+v", res.StatusCode, e)
	}
}

func TestTurnErrorRepeatedAsReplyShowsOnce(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x"})
	s.upsert(Item{ID: "u", Kind: KindUser, Text: "hi"})
	s.appendText("t", KindText, "Not logged in · Please run /login")
	s.finishStreaming()
	m.turnDone(s, "Not logged in · Please run /login. Sign in once")
	m.turnDone(s, "Not logged in · Please run /login. Sign in once")
	items, _ := s.Before("", 10)
	if len(items) != 2 || items[1].Kind != KindError || items[1].Text != "Not logged in · Please run /login. Sign in once" {
		t.Fatalf("items: %+v", items)
	}
	// A different error after a normal reply is added.
	s.appendText("t2", KindText, "Done.")
	s.finishStreaming()
	m.turnDone(s, "rate limited")
	items, _ = s.Before("", 10)
	if len(items) != 4 || items[3].Kind != KindError {
		t.Fatalf("items: %+v", items)
	}
}

func TestEventsResetWhenClientIsAhead(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x"})
	s.upsert(Item{ID: "a", Kind: KindUser, Text: "hi"})
	ev := s.Events(context.Background(), s.Info().Seq+50, time.Second)
	if !ev.Reset || len(ev.Items) != 1 {
		t.Fatalf("events: %+v", ev)
	}
}

func TestAttentionSkipsWatchedChats(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	var got []Attention
	m.OnAttention = func(a Attention) { got = append(got, a) }
	s := newSession(m, Info{ID: "x", Title: "T"})
	s.mu.Lock()
	s.lastPoll = time.Time{}
	s.mu.Unlock()
	m.turnDone(s, "")
	if len(got) != 1 || got[0].Watched || got[0].Failed || got[0].Body != "Finished" {
		t.Fatalf("unwatched: %+v", got)
	}
	_ = s.Events(context.Background(), 0, 0) // a client looks at it
	m.turnDone(s, "boom")
	if len(got) != 2 || !got[1].Watched || !got[1].Failed {
		t.Fatalf("watched: %+v", got)
	}
}

// A turn that ends while background tasks run is not the end of the work: no "Finished"
// alert (it beeped every few minutes on chats running subagents). The alert comes once the
// last task ends and the agent does not go on; a failed turn still alerts at once.
func TestTurnEndWithBackgroundWorkStaysQuiet(t *testing.T) {
	defer func(w time.Duration) { backgroundDoneWait = w }(backgroundDoneWait)
	backgroundDoneWait = 10 * time.Millisecond
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	var mu sync.Mutex
	var got []Attention
	m.OnAttention = func(a Attention) { mu.Lock(); got = append(got, a); mu.Unlock() }
	alerts := func() []Attention { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
	s := newSession(m, Info{ID: "x", Title: "T"})
	s.setBackground([]BackgroundTask{{ID: "a"}, {ID: "b"}})
	m.turnDone(s, "")
	m.turnDone(s, "")
	if a := alerts(); len(a) != 0 {
		t.Fatalf("turn ends with background work alerted: %+v", a)
	}
	m.turnDone(s, "boom")
	if a := alerts(); len(a) != 1 || !a[0].Failed {
		t.Fatalf("failed turn: %+v", a)
	}
	s.setBackground(nil)
	deadline := time.Now().Add(2 * time.Second)
	for len(alerts()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if a := alerts(); len(a) != 2 || a[1].Body != "Background work finished" {
		t.Fatalf("background done: %+v", a)
	}
}

func TestClaudeSystemNoticesAndCommandsChanged(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x"})
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}}
	feed := func(line string) {
		var l claudeLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		d.handle(l)
	}
	feed(`{"type":"system","subtype":"commands_changed","commands":[{"name":"/review","description":"Review","argumentHint":"[pr]"},{"name":"deploy","description":"Ship it"}]}`)
	if c := s.Info().Commands; len(c) != 2 || c[0].Name != "review" || c[0].Hint != "[pr]" || c[1].Name != "deploy" {
		t.Fatalf("commands: %+v", c)
	}
	feed(`{"type":"system","subtype":"notification","key":"k","text":"low one","priority":"low"}`)
	feed(`{"type":"system","subtype":"notification","key":"k","text":"Plugin updated","priority":"medium"}`)
	feed(`{"type":"system","subtype":"informational","content":"just info","level":"info"}`)
	feed(`{"type":"system","subtype":"informational","content":"Careful now","level":"warning"}`)
	feed(`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t","message":"Bash was denied by a rule"}`)
	feed(`{"type":"system","subtype":"model_refusal_fallback","trigger":"refusal","direction":"retry","original_model":"a","fallback_model":"b","request_id":null,"content":""}`)
	feed(`{"type":"system","subtype":"session_writes_lost","error_code":"ENOSPC","lost":["transcript"]}`)
	feed(`{"type":"conversation_reset","new_conversation_id":"n"}`)
	items := s.Events(context.Background(), 0, 0).Items
	for _, want := range []string{"low one", "just info", "Plugin updated", "Careful now", "Bash was denied by a rule", "switched to b", "could not save transcript (ENOSPC)"} {
		if !findText(items, KindNotice, want) {
			t.Fatalf("missing notice %q: %+v", want, items)
		}
	}
	if u := m.unknownTypes("claude"); len(u) != 0 {
		t.Fatalf("unknown types: %v", u)
	}
}

func TestCodexWarningsAndReroute(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x", Model: "gpt-a"})
	d := &codexDriver{m: m, s: s, p: Provider{ID: "codex"}}
	d.onNotify("warning", json.RawMessage(`{"message":"Sandbox is off"}`))
	d.onNotify("configWarning", json.RawMessage(`{"summary":"Bad key","details":"line 3"}`))
	d.onNotify("model/rerouted", json.RawMessage(`{"fromModel":"gpt-a","toModel":"gpt-b","reason":"x","threadId":"t","turnId":"u"}`))
	d.onNotify("remoteControl/status/changed", json.RawMessage(`{"installationId":"i","serverName":"s","status":"disabled"}`))
	items := s.Events(context.Background(), 0, 0).Items
	for _, want := range []string{"Sandbox is off", "Bad key: line 3", "from gpt-a to gpt-b"} {
		if !findText(items, KindNotice, want) {
			t.Fatalf("missing notice %q: %+v", want, items)
		}
	}
	if i := s.Info(); i.Model != "gpt-a" || i.ResolvedModel != "gpt-b" || i.ModelSwitch == nil || !i.ModelSwitch.Turn {
		t.Fatalf("a turn's reroute must keep the chosen model: %q %q %+v", i.Model, i.ResolvedModel, i.ModelSwitch)
	}
	if u := m.unknownTypes("codex"); len(u) != 0 {
		t.Fatalf("unknown types: %v", u)
	}
}

func TestAgyDefaultQuotaExplainsIneligibleAccount(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf 'Error: Eligibility check failed: Your current account is not eligible for Antigravity.\\n\\nPlease verify your account in your browser to continue:\\nhttps://accounts.google.com/x\\n'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	m := NewManager(t.TempDir(), &Launcher{Env: func() []string { return []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home} }})
	q := m.readQuota(context.Background(), Provider{ID: "agy", Name: "Antigravity", Protocol: ProtoACP, Command: []string{"agy", "acp"}, Usage: []string{"agy", "usage"}})
	if !strings.Contains(q.Error, "not eligible for Antigravity") {
		t.Fatalf("quota error: %q", q.Error)
	}
}

func TestCodexConfiguredModelNotOffered(t *testing.T) {
	m, _ := newTestManager(t)
	dir := filepath.Join(t.TempDir(), "unoffered")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := waitFor(t, m, info.ID, "notice", func(i Info, items []Item) bool {
		return findText(items, KindNotice, "gpt-not-for-this-plan is not offered")
	})
	if got.Model != "gpt-x" {
		t.Fatalf("model: %q", got.Model)
	}
	// A model the owner chose stays.
	info, err = m.Create(CreateRequest{Provider: "codex", Cwd: dir, Model: "gpt-custom"})
	if err != nil {
		t.Fatal(err)
	}
	got, items := waitFor(t, m, info.ID, "started", func(i Info, _ []Item) bool { return i.NativeID != "" })
	if got.Model != "gpt-custom" || findText(items, KindNotice, "not offered") {
		t.Fatalf("chosen model changed: %q %+v", got.Model, items)
	}
}

func TestAttentionFollowsTheOwner(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	var got []Attention
	var cleared []string
	m.OnAttention = func(a Attention) { got = append(got, a) }
	m.OnResolved = func(i Info) { cleared = append(cleared, i.ID) }
	s := newSession(m, Info{ID: "x", Title: "T"})
	s.mu.Lock()
	s.lastPoll = time.Time{}
	s.mu.Unlock()

	// Nobody here: the other devices are told; answering takes their alert down once.
	m.turnDone(s, "")
	if len(got) != 1 || got[0].Watched || got[0].Here {
		t.Fatalf("away: %+v", got)
	}
	m.resolved(s)
	m.resolved(s)
	if len(cleared) != 1 || cleared[0] != "x" {
		t.Fatalf("cleared: %v", cleared)
	}

	// A background poll (active=0) is not someone looking.
	_ = s.EventsFor(context.Background(), 0, 0, false)
	m.turnDone(s, "")
	if !(len(got) == 2 && !got[1].Watched && !got[1].Here) {
		t.Fatalf("background poll: %+v", got[1])
	}

	// The owner is using Covey here: this device alone, and the earlier alert elsewhere clears.
	var localCleared []string
	m.OnLocalResolved = func(i Info) { localCleared = append(localCleared, i.ID) }
	m.NoteHere()
	m.turnDone(s, "boom")
	if !got[2].Here || got[2].Watched || len(cleared) != 2 {
		t.Fatalf("here: %+v cleared %v", got[2], cleared)
	}
	m.resolved(s) // nothing went out to the other devices, but local tray/notification clears
	if len(cleared) != 2 {
		t.Fatalf("cleared again: %v", cleared)
	}
	if len(localCleared) == 0 || localCleared[len(localCleared)-1] != "x" {
		t.Fatalf("localCleared: %v", localCleared)
	}

	// A quiet chat (warm-up, smoke check) never sends a clear (remote or local).
	prevLocal := len(localCleared)
	m.hereAt = time.Time{}
	q := newSession(m, Info{ID: "q"})
	q.quiet = true
	q.alertedAway = true
	m.resolved(q)
	if len(cleared) != 2 || len(localCleared) != prevLocal {
		t.Fatalf("quiet: cleared=%v localCleared=%v", cleared, localCleared)
	}
}

func TestHereOnlyFromThisDevicesApp(t *testing.T) {
	m, _ := newTestManager(t)
	h := m.Handler()
	post := func(query string, peer bool) map[string]bool {
		r := httptest.NewRequest(http.MethodPost, Prefix+"/here"+query, nil)
		if peer {
			r.Header.Set(PeerHeader, "phone")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]bool
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	if post("?active=1", true)["here"] || m.here() {
		t.Fatal("a paired device's request counted as the owner being here")
	}
	if post("?active=0", false)["here"] || m.here() {
		t.Fatal("a background request counted as here")
	}
	if !post("?active=1", false)["here"] || !m.here() {
		t.Fatal("the app in front did not count as here")
	}
}

func TestAlertReplyContinuesAFinishedChat(t *testing.T) {
	m, _ := newTestManager(t)
	if err := m.AlertAnswer(ChatAgent("nochat"), "", "  "); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("empty reply: %v", err)
	}
	if err := m.AlertAnswer(ChatAgent("nochat"), "", "go on"); err == nil {
		t.Fatal("a reply to a missing chat succeeded")
	}
	if a := ChatAgent("c1"); a != "chat:c1" {
		t.Fatal(a)
	}
}

func TestAccountQuotasListEachSignIn(t *testing.T) {
	m, _ := newTestManager(t)
	set := m.Settings()
	set.Logins = append(set.Logins, Login{Provider: "claude", Name: "work", ConfigDir: t.TempDir(),
		Usage: []string{"sh", "-c", `echo '{"five_hour":{"used_percent":30},"seven_day":{"used_percent":80}}'`}})
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	var work *Quota
	for _, q := range m.AccountQuotas(false) {
		if q.Provider == "claude" && q.Account == "work" {
			work = &q
		}
	}
	if work == nil || work.Name != "Claude Code · work" || len(work.Limits) != 2 || work.Limits[1].UsedPercent != 80 {
		t.Fatalf("work: %+v", work)
	}
	r := httptest.NewRequest(http.MethodGet, Prefix+"/quota?accounts=1", nil)
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"account":"work"`) {
		t.Fatalf("api: %s", w.Body.String())
	}
}

func TestNewChatKnowsEachSignInsModels(t *testing.T) {
	m, _ := newTestManager(t)
	// Chosen at the start: the agent starts on that model and effort.
	info, err := m.Create(CreateRequest{Provider: "claude", Cwd: t.TempDir(), Model: "sonnet", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "models", func(i Info, _ []Item) bool { return len(i.Models) > 0 })
	if got, _ := m.Get(info.ID); got.Info().Effort != "high" || got.Info().Model != "sonnet" {
		t.Fatalf("start: %+v", got.Info())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(m.Known()["claude"].Models) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	k := m.Known()["claude"]
	if len(k.Models) != 1 || k.Models[0].ID != "sonnet" || len(k.Models[0].Efforts) != 2 || k.Effort != "high" {
		t.Fatalf("known: %+v", k)
	}
	if _, ok := m.Known()["codex"]; ok {
		t.Fatal("an agent never started has no models")
	}
	r := httptest.NewRequest(http.MethodGet, Prefix, nil)
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"known_models":{"claude":{"models":[{"id":"sonnet"`) {
		t.Fatalf("overview: %s", w.Body.String())
	}
	if knownKey("codex", "work") != "codex/work" {
		t.Fatal("key per sign-in")
	}
}

// Codex fixes a turn's sandbox when the turn starts: YOLO chosen mid-turn applies from the next
// turn and never interrupts the running one.
func TestCodexMCPConfirmationWaitsForOwnerInYOLO(t *testing.T) {
	m, _ := newTestManager(t)
	notices := make(chan Attention, 4)
	m.OnAttention = func(a Attention) { notices <- a }
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Mode: "yolo",
		Interaction: ModeUnattended, Prompt: "Check Flutter DTD", origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "MCP confirmation", func(i Info, items []Item) bool {
		req := openRequest(items)
		return i.Status == StatusWaiting && req != nil && req.Request.Title == "flutter asks for approval"
	})
	select {
	case a := <-notices:
		if a.OperatorTarget() != "phone" || a.RequestID != "" || a.Body != "Open the chat to review the tool request." {
			t.Fatalf("MCP confirmation wasn't routed to the operating device: %+v", a)
		}
	case <-time.After(time.Second):
		t.Fatal("MCP confirmation did not request the owner's attention")
	}
	if err := m.Answer(info.ID, Answer{Request: openRequest(items).ID, Choice: "accept"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "accepted MCP confirmation", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "DTD confirmed")
	})
}

func TestNewCodexChatStartsWithYOLOPermissions(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Mode: "yolo", Prompt: "Run the first turn"})
	if err != nil {
		t.Fatal(err)
	}
	got, items := waitFor(t, m, info.ID, "full access first turn", func(i Info, items []Item) bool {
		return i.Status == StatusIdle && findText(items, KindText, "full access now")
	})
	if got.Mode != "yolo" || got.ActiveMode != "" || openRequest(items) != nil {
		t.Fatalf("new Codex chat did not apply YOLO on its first turn: mode=%q active=%q", got.Mode, got.ActiveMode)
	}
}

func TestCodexModeChangeAppliesNextTurn(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Prompt: "list files"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "approval", func(i Info, items []Item) bool { return openRequest(items) != nil })
	yolo := "yolo"
	if _, err := m.Configure(info.ID, ConfigRequest{Mode: &yolo}); err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, info.ID, "notice", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Kind == KindNotice && strings.Contains(it.Text, "from Codex's next turn") {
				return true
			}
		}
		return false
	})
	time.Sleep(300 * time.Millisecond)
	s, _ := m.Get(info.ID)
	ev := s.Events(context.Background(), 0, 0)
	if !ev.Info.busy() || openRequest(ev.Items) == nil {
		t.Fatalf("the running turn was interrupted: %+v %+v", *ev.Info, items)
	}
	if ev.Info.Mode != "yolo" || ev.Info.ActiveMode != "auto" {
		t.Fatalf("the configured and active modes are wrong: %+v", *ev.Info)
	}
}

// A chat in the home folder sees ~/.codex/config.toml as a project config; when that is the
// sign-in's own config (linked), Codex's "ignored keys" warning is dropped. Others stay.
func TestCodexOwnConfigWarningDropped(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "w", Provider: "codex"})
	shared := filepath.Join(m.home(), ".codex", "config.toml")
	writeFile(t, shared, "notify = [\"x\"]\n")
	signin := t.TempDir()
	if err := os.Symlink(shared, filepath.Join(signin, "config.toml")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), ".codex", "config.toml")
	writeFile(t, other, "notify = [\"y\"]\n")
	d := &codexDriver{m: m, s: s, p: Provider{ID: "codex"}, cmd: &exec.Cmd{Env: []string{"CODEX_HOME=" + signin}}}
	warn := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"summary": "Ignored unsupported project-local config keys in " + path + ": notify. If you want these settings to apply, manually set them in your user-level config.toml."})
		return b
	}
	d.onNotify("configWarning", warn(shared))
	d.onNotify("configWarning", warn(other))
	// Codex sends it right after initialize, before the driver has stored its process: the
	// sign-in folder comes from the provider then.
	elsewhere := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, elsewhere, "notify = [\"z\"]\n")
	early := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(early, "config.toml")); err != nil {
		t.Fatal(err)
	}
	(&codexDriver{m: m, s: s, p: Provider{ID: "codex", Env: map[string]string{"CODEX_HOME": early}}}).
		onNotify("configWarning", warn(elsewhere))
	var notes []string
	for _, it := range s.Events(context.Background(), 0, 0).Items {
		if it.Kind == KindNotice {
			notes = append(notes, it.Text)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], other) {
		t.Fatalf("notices: %q", notes)
	}
}

// A chat whose agent has gone (handed over at a usage limit, stopped, crashed) shows no
// command as still running: nothing would ever report it finished.
func TestAgentGoneEndsRunningTools(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x"})
	s.upsert(Item{ID: "c1", Kind: KindTool, Tool: &Tool{Kind: "exec", Status: "running", Input: "set -eu"}})
	s.upsert(Item{ID: "c2", Kind: KindTool, Tool: &Tool{Kind: "exec", Status: "done"}})
	s.upsert(Item{ID: "a1", Kind: KindTool, Tool: &Tool{Kind: "task", Status: "done"}, Agent: &SubAgent{Status: "running"}})
	seq := s.Info().Seq
	s.endRunning()
	for id, want := range map[string]string{"c1": "failed", "c2": "done"} {
		if it, _ := s.item(id); it.Tool.Status != want {
			t.Errorf("%s: %s, want %s", id, it.Tool.Status, want)
		}
	}
	if it, _ := s.item("a1"); it.Agent.Status != "failed" {
		t.Errorf("helper still %s", it.Agent.Status)
	}
	if ev := s.Events(context.Background(), seq, 0); len(ev.Items) != 2 {
		t.Fatalf("clients told about %d items, want 2", len(ev.Items))
	}
}

func TestFocusEventsLeaveOutToolsAndThoughts(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Mode: CoveyYOLO, Prompt: "edit please"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "idle with a tool run", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Tool != nil && it.Tool.Status == "done" {
				return i.Status == StatusIdle
			}
		}
		return false
	})
	s, _ := m.Get(info.ID)
	full := s.EventsFocus(context.Background(), 0, 0, true, false)
	focus := s.EventsFocus(context.Background(), 0, 0, true, true)
	kinds := func(items []Item) map[string]int {
		out := map[string]int{}
		for _, it := range items {
			out[it.Kind]++
		}
		return out
	}
	if kinds(full.Items)[KindTool] == 0 || kinds(full.Items)[KindThought] == 0 {
		t.Fatalf("the fake chat should hold a tool run and a thought: %v", kinds(full.Items))
	}
	got := kinds(focus.Items)
	if got[KindTool] != 0 || got[KindThought] != 0 || got[KindText] == 0 || got[KindUser] == 0 || !focus.Reset {
		t.Fatalf("focus items: %v", got)
	}
	older, _ := s.BeforeFocus("", 100, true)
	if k := kinds(older); k[KindTool] != 0 || k[KindText] == 0 {
		t.Fatalf("older focus items: %v", k)
	}
}

func TestChatAlertSubscriptions(t *testing.T) {
	m, _ := newTestManager(t)
	m.PeerName = func(id string) string {
		return map[string]string{"phone": "POCO", "tablet": "Vivo"}[id]
	}
	m.DeviceName = func() string { return "laptop" }
	s, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := m.ChatAlerts(s.ID, "phone")
	if len(list) != 1 || list[0].Device != "phone" || !list[0].You || list[0].Name != "POCO" {
		t.Fatalf("default: %+v", list)
	}
	// The tablet subscribes itself; the laptop (this device) too.
	if list, _ = m.SetChatAlert(s.ID, "tablet", "", true); len(list) != 2 {
		t.Fatalf("tablet: %+v", list)
	}
	if list, _ = m.SetChatAlert(s.ID, "", "", true); len(list) != 3 || list[2].Device != SelfDevice {
		t.Fatalf("self: %+v", list)
	}
	// The tablet removes the phone.
	if list, _ = m.SetChatAlert(s.ID, "tablet", "phone", false); len(list) != 2 {
		t.Fatalf("remove: %+v", list)
	}
	if _, err := m.SetChatAlert(s.ID, "tablet", "stranger", true); err == nil {
		t.Fatal("an unpaired device was subscribed")
	}
	got, _ := m.Get(s.ID)
	if d := got.Info().AlertDevices(); len(d) != 2 || d[0] != "tablet" || d[1] != SelfDevice {
		t.Fatalf("saved: %v", d)
	}
}

func TestWorkedTimeAddsEndedTurns(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := m.Get(info.ID)
	s.stopDriver()
	s.setStatus(StatusIdle, "")
	before := s.Info().WorkedMS
	s.setStatus(StatusWorking, "Thinking")
	s.mu.Lock()
	s.info.TurnStarted -= 1500 // the turn began 1.5 s ago
	s.mu.Unlock()
	s.setStatus(StatusIdle, "")
	if w := s.Info().WorkedMS - before; w < 1500 || w > 60_000 {
		t.Fatalf("worked %d ms", w)
	}
}

func TestNotedLimitsBelongToTheChatsSignIn(t *testing.T) {
	m, _ := newTestManager(t)
	p := Provider{ID: "claude", Name: "Claude Code"}
	m.noteLimits(p, "work", []Limit{{Window: "5h", UsedPercent: 38}})
	if got := m.cachedLimits("claude", "work"); len(got) != 1 || got[0].UsedPercent != 38 {
		t.Fatalf("work: %+v", got)
	}
	if got := m.cachedLimits("claude", ""); len(got) != 0 {
		t.Fatalf("the default sign-in got another sign-in's limits: %+v", got)
	}
}

func TestMobileHistoryCountsMessagesAmongToolEventsAndCapsBytes(t *testing.T) {
	m, _ := newTestManager(t)
	s := newSession(m, Info{ID: "history"})
	for i := 0; i < 24; i++ {
		id := strconv.Itoa(i)
		s.upsert(Item{ID: "u-" + id, Kind: KindUser, Text: "Question " + id})
		for n := 0; n < 8; n++ {
			s.upsert(Item{ID: "tool-" + id + "-" + strconv.Itoa(n), Kind: KindTool, Tool: &Tool{Name: "read"}})
		}
		s.upsert(Item{ID: "a-" + id, Kind: KindText, Text: "Answer " + id})
	}
	s.upsert(Item{ID: "later", Kind: KindUser, Text: "Recent question"})
	page, more := s.BeforePage("later", 96, false, 16)
	if len(page) != 80 || page[0].ID != "u-16" || page[len(page)-1].ID != "a-23" || !more {
		t.Fatalf("expected eight conversations with their activity, got %d items (more=%t)", len(page), more)
	}
	for i := 0; i < 32; i++ {
		s.upsert(Item{ID: "large-" + strconv.Itoa(i), Kind: KindTool, Tool: &Tool{Name: "read", Output: strings.Repeat("x", maxOutput)}})
	}
	page, more = s.BeforePage("", 96, false, 16)
	raw, _ := json.Marshal(page)
	if len(page) < 2 || len(raw) > 160<<10 || !more {
		t.Fatalf("expected a bounded page for larger tool output, got %d items and %d bytes (more=%t)", len(page), len(raw), more)
	}
}

func TestRemotePageKeepsOnlyRecentItems(t *testing.T) {
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir(), Mode: CoveyYOLO, Prompt: "edit please"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, info.ID, "idle", func(i Info, _ []Item) bool { return i.Status == StatusIdle })
	s, _ := m.Get(info.ID)
	for i := 0; i < 50; i++ {
		s.upsert(Item{ID: "n-page-" + strconv.Itoa(i), Kind: KindNotice, Text: "note"})
	}
	page := s.EventsPage(context.Background(), 0, 0, true, false, 30)
	if !page.Reset || len(page.Items) != 30 || !page.More || page.Items[29].ID != "n-page-49" {
		t.Fatalf("page: reset %v, %d items, more %v", page.Reset, len(page.Items), page.More)
	}
	focus := s.EventsPage(context.Background(), 0, 0, true, true, 10)
	if len(focus.Items) != 10 || !focus.More {
		t.Fatalf("focus page: %d items, more %v", len(focus.Items), focus.More)
	}
	// keep beyond the limit (or 0) is the usual reset.
	if all := s.EventsPage(context.Background(), 0, 0, true, false, 0); len(all.Items) <= 30 {
		t.Fatalf("full reset: %d items", len(all.Items))
	}
	older, more := s.BeforeFocus(page.Items[0].ID, 30, false)
	if len(older) == 0 || !more && len(older) == 30 {
		t.Fatalf("older: %d more %v", len(older), more)
	}
}

func TestProjectChatSettingsAreSharedAndPersisted(t *testing.T) {
	m, _ := newTestManager(t)
	dir := t.TempDir()
	add := func(m *Manager, id, cwd, provider string, quick bool) *Session {
		t.Helper()
		s := newSession(m, Info{ID: id, Cwd: cwd, Quick: quick, Provider: provider, Mode: "auto"})
		m.registerChat(s)
		return s
	}
	a := add(m, "a", dir, "codex", false)
	b := add(m, "b", dir+"/", "codex", false)
	c := add(m, "c", dir, "claude", false)
	quick := add(m, "quick", dir, "codex", true)
	other := add(m, "other", t.TempDir(), "codex", false)

	if _, err := m.SetChatAlert(a.Info().ID, "phone", "", true); err != nil {
		t.Fatal(err)
	}
	interaction, mode := ModeUnattended, "yolo"
	if _, err := m.Configure(a.Info().ID, ConfigRequest{Interaction: &interaction, Mode: &mode}); err != nil {
		t.Fatal(err)
	}
	reloaded := NewManager(m.State, &Launcher{})
	future := add(reloaded, "future", dir, "codex", false)
	for _, s := range []*Session{a, b, c, future} {
		i := s.Info()
		if !i.ProjectSettings || i.Interaction != interaction || !slices.Equal(i.AlertDevices(), []string{SelfDevice, "phone"}) {
			t.Fatalf("shared settings missing on %s: %+v", i.ID, i)
		}
		if i.Provider == "codex" && i.Mode != mode || i.Provider == "claude" && i.Mode != "auto" {
			t.Fatalf("incorrect %s mode: %s", i.Provider, i.Mode)
		}
	}
	for _, s := range []*Session{quick, other} {
		i := s.Info()
		if i.Interaction != "" || i.Mode != "auto" || !slices.Equal(i.AlertDevices(), []string{SelfDevice}) {
			t.Fatalf("settings spread outside the project: %+v", i)
		}
	}

	for _, device := range []string{"phone", SelfDevice} {
		if _, err := m.SetChatAlert(b.Info().ID, "", device, false); err != nil {
			t.Fatal(err)
		}
	}
	future = add(NewManager(m.State, &Launcher{}), "empty", dir, "codex", false)
	if !future.Info().AlertsSet || len(future.Info().AlertDevices()) != 0 {
		t.Fatal("removing the last alert subscription was lost on restart")
	}
}

func TestProjectChatAlertsFollowEachStarter(t *testing.T) {
	m := NewManager(t.TempDir(), &Launcher{})
	dir := t.TempDir()
	add := func(i Info) {
		t.Helper()
		i.Cwd = dir
		s := newSession(m, i)
		m.registerChat(s)
		if err := s.save(); err != nil {
			t.Fatal(err)
		}
	}
	add(Info{ID: "first", Origin: "phone", Created: 1})
	add(Info{ID: "local", Created: 2})
	add(Info{ID: "remote", Origin: "tablet", Created: 3})
	// Older versions saved the first chat's device even without a project preference.
	old := newSession(m, Info{ID: "old", Cwd: dir, Created: 4, ProjectSettings: true,
		AlertsSet: true, AlertsTo: []string{"phone"}})
	if err := old.save(); err != nil {
		t.Fatal(err)
	}
	for _, manager := range []*Manager{m, NewManager(m.State, &Launcher{})} {
		for id, want := range map[string]string{"first": "phone", "local": SelfDevice, "remote": "tablet", "old": SelfDevice} {
			if id == "old" && manager == m {
				continue
			}
			devices, err := manager.ChatAlerts(id, "")
			if err != nil || len(devices) != 1 || devices[0].Device != want {
				t.Errorf("%s: got %+v, %v, want %s", id, devices, err, want)
			}
		}
	}
}

func TestChatNoticesFollowLocalPresence(t *testing.T) {
	m := NewManager(t.TempDir(), &Launcher{})
	var got []bool
	m.OnNotice = func(n Notice) { got = append(got, n.Here) }
	m.notify(Notice{Kind: NoticeLoop, Chat: &Info{Origin: "phone"}})
	m.NoteHere()
	m.notify(Notice{Kind: NoticeFailover, Chat: &Info{Origin: "phone"}})
	if !slices.Equal(got, []bool{false, true}) {
		t.Fatalf("local presence on notices: %v", got)
	}
}
