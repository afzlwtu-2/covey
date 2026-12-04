package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"covey/internal/agents/agenttest"
)

func TestMain(m *testing.M) {
	if os.Getenv(agenttest.EnvVar) == "1" {
		agenttest.Main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type harness struct {
	t      *testing.T
	m      *Manager
	srv    *httptest.Server
	alerts chan Alert
	dir    string
	cwd    string
}

func newHarness(t *testing.T, stateDir string, extraEnv ...string) *harness {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if stateDir == "" {
		stateDir = t.TempDir()
	}
	h := &harness{t: t, alerts: make(chan Alert, 64), dir: stateDir, cwd: t.TempDir()}
	env := append(os.Environ(), agenttest.EnvVar+"=1", "HOME="+h.cwd)
	env = append(env, extraEnv...)
	h.m, err = NewManager(Options{StateDir: stateDir, Env: func() []string { return env }, DefaultEnabled: true,
		Providers: []Provider{{ID: "fake", Label: "Fake", Command: exe}, {ID: "missing", Label: "Missing", Command: "covey-no-such-agent", Package: "@x/y"}},
		Alert:     func(a Alert) { h.alerts <- a }})
	if err != nil {
		t.Fatal(err)
	}
	h.srv = httptest.NewServer(http.StripPrefix("/agents/v1", h.m.Handler()))
	t.Cleanup(func() { h.srv.Close(); h.m.Close() })
	return h
}

func (h *harness) do(method, path string, body any) (int, map[string]any) {
	h.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, h.srv.URL+"/agents/v1"+path, rd)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (h *harness) create(prompt, mode string) string {
	h.t.Helper()
	code, out := h.do("POST", "/sessions", map[string]any{"providerId": "fake", "cwd": h.cwd, "prompt": prompt, "mode": mode})
	if code != 200 {
		h.t.Fatalf("create: %d %v", code, out)
	}
	return out["id"].(string)
}

type snap struct {
	Seq      int64   `json:"seq"`
	Partial  bool    `json:"partial"`
	Summary  Summary `json:"summary"`
	Settings struct {
		Models    []NamedItem `json:"models"`
		Efforts   []NamedItem `json:"efforts"`
		Effort    string      `json:"effort"`
		CanResume bool        `json:"canResume"`
	} `json:"settings"`
	Items []storedItemOut `json:"items"`
}

// storedItemOut decodes the wire form of Item (including false booleans).
type storedItemOut struct {
	ID        string       `json:"id"`
	Kind      string       `json:"kind"`
	Text      string       `json:"text"`
	Markdown  string       `json:"markdown"`
	Streaming *bool        `json:"streaming"`
	ToolKind  string       `json:"toolKind"`
	Title     string       `json:"title"`
	Status    string       `json:"status"`
	Input     string       `json:"input"`
	Output    string       `json:"output"`
	Diff      string       `json:"diff"`
	RequestID string       `json:"requestId"`
	Summary   string       `json:"summary"`
	Options   []PermOption `json:"options"`
	Resolved  string       `json:"resolved"`
	Steps     []PlanStep   `json:"steps"`
	Error     *bool        `json:"error"`
	At        string       `json:"at"`
}

func (h *harness) snapshot(id string, since int64) snap {
	h.t.Helper()
	s := h.m.session(id)
	if s == nil {
		h.t.Fatalf("no session %s", id)
	}
	b, sub := s.subscribe(since, 0)
	s.unsubscribe(sub)
	var out snap
	if err := json.Unmarshal(b, &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) waitSnap(id, what string, ok func(snap) bool) snap {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		s := h.snapshot(id, 0)
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			b, _ := json.MarshalIndent(s, "", " ")
			h.t.Fatalf("timed out waiting for %s; state: %s", what, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *harness) waitAlert(kind string) Alert {
	h.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case a := <-h.alerts:
			if a.Kind == kind {
				return a
			}
		case <-timeout:
			h.t.Fatalf("no %s alert", kind)
		}
	}
}

func find(items []storedItemOut, pred func(storedItemOut) bool) *storedItemOut {
	for i := range items {
		if pred(items[i]) {
			return &items[i]
		}
	}
	return nil
}

func kindIs(k string) func(storedItemOut) bool {
	return func(it storedItemOut) bool { return it.Kind == k }
}

func idle(s snap) bool { return s.Summary.Status == "idle" }

func TestSessionSelectionFollowsModelCapabilities(t *testing.T) {
	h := newHarness(t, "", "COVEY_FAKE_CONFIG=1")
	code, out := h.do("POST", "/sessions", map[string]any{"providerId": "fake", "prompt": "hello", "effort": "high"})
	if code != 200 {
		t.Fatalf("create: %d %v", code, out)
	}
	id := out["id"].(string)
	initial := h.waitSnap(id, "idle", idle)
	if initial.Summary.Cwd != h.cwd || initial.Settings.Effort != "high" || len(initial.Settings.Models) != 2 {
		t.Fatalf("initial session: %+v", initial)
	}
	path := "/sessions/" + id + "/selection"
	set := func(kind, value string, want int) {
		t.Helper()
		if code, out := h.do("POST", path, map[string]string{"kind": kind, "value": value}); code != want {
			t.Fatalf("set %s %s: %d %v", kind, value, code, out)
		}
	}
	set("model", "fake-small", 200)
	small := h.snapshot(id, 0)
	if small.Summary.Model != "fake-small" || small.Settings.Effort != "" || len(small.Settings.Efforts) != 0 {
		t.Fatalf("small model settings: %+v %+v", small.Summary, small.Settings)
	}
	set("effort", "high", 409)
	set("model", "fake-large", 200)
	set("effort", "high", 200)
	if got := h.snapshot(id, 0).Settings.Effort; got != "high" {
		t.Fatalf("effort after live change: %s", got)
	}
	if code, _ := h.do("DELETE", "/sessions/"+id, nil); code != 200 {
		t.Fatalf("end: %d", code)
	}
	h.waitSnap(id, "session process stopped", func(s snap) bool { return s.Settings.CanResume })
	if code, _ := h.do("POST", "/sessions/"+id+"/resume", nil); code != 200 {
		t.Fatalf("resume: %d", code)
	}
	resumed := h.waitSnap(id, "resumed session", idle)
	if resumed.Settings.Effort != "high" {
		t.Fatalf("effort after resume: %s", resumed.Settings.Effort)
	}
	for _, item := range resumed.Items {
		if item.Kind == "user" && item.Text != "hello" {
			t.Fatalf("resume added a prompt: %+v", item)
		}
	}
}

func TestHelloTurnOverWebSocket(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("hello there", "auto-accept-edits")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.srv.URL, "http")+"/agents/v1/events?session="+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	var last int64
	var final Summary
	for final.Status != "idle" {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ev struct {
			Type    string  `json:"type"`
			Seq     int64   `json:"seq"`
			Summary Summary `json:"summary"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Type != "snapshot" && ev.Seq <= last {
			t.Fatalf("seq not increasing: %d after %d (%s)", ev.Seq, last, b)
		}
		last = ev.Seq
		if ev.Type == "summary" || ev.Type == "snapshot" {
			final = ev.Summary
		}
	}
	s := h.snapshot(id, 0)
	if s.Summary.Mode != "auto-accept-edits" || s.Summary.Model != "fake-large" || s.Summary.Title != "hello there" || s.Summary.ProviderID != "fake" {
		t.Fatalf("summary: %+v", s.Summary)
	}
	if u := find(s.Items, kindIs("user")); u == nil || u.Text != "hello there" {
		t.Fatalf("user item: %+v", u)
	}
	if r := find(s.Items, kindIs("reasoning")); r == nil || r.Text != "thinking hard" || r.Streaming == nil || *r.Streaming {
		t.Fatalf("reasoning: %+v", r)
	}
	if a := find(s.Items, kindIs("assistant")); a == nil || a.Markdown != "Hello world" || a.Streaming == nil || *a.Streaming {
		t.Fatalf("assistant: %+v", a)
	}
	if p := find(s.Items, kindIs("plan")); p == nil || len(p.Steps) != 2 || !p.Steps[0].Done || p.Steps[1].Done || p.Steps[0].Text != "Say hello" {
		t.Fatalf("plan: %+v", p)
	}
	if n := find(s.Items, func(it storedItemOut) bool { return it.Kind == "notice" && strings.Contains(it.Text, "Accept Edits") }); n == nil {
		t.Fatalf("mode notice missing: %+v", s.Items)
	}
	if a := h.waitAlert("done"); a.Source != "fake" || a.Title != "Fake finished" {
		t.Fatalf("done alert: %+v", a)
	}
	// Session list and providers.
	code, out := h.do("GET", "/sessions", nil)
	if code != 200 || len(out["sessions"].([]any)) != 1 {
		t.Fatalf("sessions: %d %v", code, out)
	}
	code, out = h.do("GET", "/providers", nil)
	provs := out["providers"].([]any)
	fake, missing := provs[0].(map[string]any), provs[1].(map[string]any)
	if code != 200 || fake["installed"] != true || fake["ready"] != true || fake["protocolVersion"].(float64) != 1 ||
		len(fake["models"].([]any)) != 2 || len(fake["modes"].([]any)) != 3 {
		t.Fatalf("fake provider: %v", fake)
	}
	if missing["installed"] != false || !strings.Contains(missing["message"].(string), "Manage agents") || missing["enabled"] != false || fake["enabled"] != true {
		t.Fatalf("missing provider: %v", missing)
	}
}

func TestPermissionFlow(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("edit it", "")
	s := h.waitSnap(id, "permission", func(s snap) bool { return s.Summary.Status == "waiting" })
	perm := find(s.Items, kindIs("permission"))
	if perm == nil || perm.Summary != "Edit notes.txt" || len(perm.Options) != 2 || !perm.Options[0].Allow || perm.Options[1].Allow {
		t.Fatalf("permission item: %+v", perm)
	}
	tool := find(s.Items, kindIs("tool"))
	if tool == nil || tool.ToolKind != "edit" || tool.Status != "running" || !strings.Contains(tool.Diff, "-b\n+B\n") {
		t.Fatalf("tool item: %+v", tool)
	}
	if a := h.waitAlert("approval"); a.Title != "Fake needs your approval" || a.Body != "Edit notes.txt" {
		t.Fatalf("approval alert: %+v", a)
	}
	if code, _ := h.do("POST", "/sessions/"+id+"/permission", map[string]string{"requestId": perm.RequestID, "optionId": "nope"}); code != 400 {
		t.Fatalf("invalid option: %d", code)
	}
	if code, out := h.do("POST", "/sessions/"+id+"/permission", map[string]string{"requestId": perm.RequestID, "optionId": "allow"}); code != 200 {
		t.Fatalf("answer: %d %v", code, out)
	}
	s = h.waitSnap(id, "turn end", idle)
	if p := find(s.Items, kindIs("permission")); p.Resolved != "allow" {
		t.Fatalf("resolved: %+v", p)
	}
	tool = find(s.Items, kindIs("tool"))
	if tool.Status != "done" || tool.Output != "wrote 1 file" || !strings.Contains(tool.Diff, "@@ -1,3 +1,3 @@") {
		t.Fatalf("tool after: %+v", tool)
	}
	if code, _ := h.do("POST", "/sessions/"+id+"/permission", map[string]string{"requestId": perm.RequestID, "optionId": "allow"}); code != 409 {
		t.Fatalf("second answer: %d", code)
	}
	// A shell tool: command as input, raw output.
	if code, _ := h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "shell please"}); code != 200 {
		t.Fatal("prompt")
	}
	s = h.waitSnap(id, "shell", func(s snap) bool {
		return idle(s) && find(s.Items, func(it storedItemOut) bool { return it.ToolKind == "shell" && it.Status == "done" }) != nil
	})
	sh := find(s.Items, func(it storedItemOut) bool { return it.ToolKind == "shell" })
	if sh.Input != "ls -la" || sh.Output != "file1\nfile2" || sh.Title != "Run ls" {
		t.Fatalf("shell tool: %+v", sh)
	}
}

func TestCancelAnswersPendingPermission(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("edit it", "")
	h.waitSnap(id, "permission", func(s snap) bool { return s.Summary.Status == "waiting" })
	if code, _ := h.do("POST", "/sessions/"+id+"/cancel", nil); code != 200 {
		t.Fatal("cancel")
	}
	s := h.waitSnap(id, "cancelled turn", idle)
	if p := find(s.Items, kindIs("permission")); p.Resolved != "cancelled" {
		t.Fatalf("permission: %+v", p)
	}
	if find(s.Items, func(it storedItemOut) bool { return it.Kind == "notice" && it.Text == "Cancelled" }) == nil {
		t.Fatalf("no Cancelled notice: %+v", s.Items)
	}
	if tool := find(s.Items, kindIs("tool")); tool.Status != "failed" {
		t.Fatalf("tool: %+v", tool)
	}
}

func TestCancelStreamingAndQueue(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("slow", "")
	h.waitSnap(id, "streaming", func(s snap) bool {
		a := find(s.Items, kindIs("assistant"))
		return a != nil && len(a.Markdown) >= 3
	})
	// Queued behind the running turn.
	if code, _ := h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "after"}); code != 200 {
		t.Fatal("queue")
	}
	h.do("POST", "/sessions/"+id+"/cancel", nil)
	s := h.waitSnap(id, "cancel", idle)
	if find(s.Items, func(it storedItemOut) bool { return it.Kind == "notice" && strings.Contains(it.Text, "queued prompt") }) == nil {
		t.Fatalf("queue not dropped: %+v", s.Items)
	}
	if a := find(s.Items, kindIs("assistant")); a.Streaming == nil || *a.Streaming {
		t.Fatalf("still streaming: %+v", a)
	}
	// Streaming was coalesced: far fewer item events than chunks.
	if s.Seq > 200 {
		t.Fatalf("too many events: %d", s.Seq)
	}
}

func TestFailedTurnThenRecovery(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("fail now", "")
	s := h.waitSnap(id, "error", func(s snap) bool { return s.Summary.Status == "error" })
	if n := find(s.Items, kindIs("notice")); n == nil || n.Error == nil || !*n.Error || !strings.Contains(n.Text, "model backend unavailable") {
		t.Fatalf("error notice: %+v", n)
	}
	if a := h.waitAlert("failed"); a.Title != "Fake failed" {
		t.Fatalf("failed alert: %+v", a)
	}
	h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain"})
	h.waitSnap(id, "recovered", func(s snap) bool {
		return idle(s) && find(s.Items, func(it storedItemOut) bool { return it.Markdown == "ok" }) != nil
	})
	// The agent process dies: error with its stderr.
	h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "crash"})
	s = h.waitSnap(id, "crash", func(s snap) bool {
		return s.Summary.Status == "error" && find(s.Items, func(it storedItemOut) bool { return strings.Contains(it.Text, "fake crash") }) != nil
	})
}

func TestModeChangeAndValidation(t *testing.T) {
	h := newHarness(t, "")
	id := h.create("plain", "")
	s := h.waitSnap(id, "idle", idle)
	if s.Summary.Mode != "approval-required" {
		t.Fatalf("initial mode from agent default: %q", s.Summary.Mode)
	}
	if code, _ := h.do("POST", "/sessions/"+id+"/mode", map[string]string{"mode": "yolo"}); code != 400 {
		t.Fatal("invalid mode accepted")
	}
	if code, out := h.do("POST", "/sessions/"+id+"/mode", map[string]string{"mode": "full-access"}); code != 200 {
		t.Fatalf("mode: %d %v", code, out)
	}
	s = h.waitSnap(id, "mode", func(s snap) bool { return s.Summary.Mode == "full-access" })
	// "auto" is not offered: the safer accept-edits mode is used and reported.
	if code, _ := h.do("POST", "/sessions/"+id+"/mode", map[string]string{"mode": "auto"}); code != 200 {
		t.Fatal("auto")
	}
	s = h.waitSnap(id, "fallback", func(s snap) bool { return s.Summary.Mode == "auto-accept-edits" })
	if find(s.Items, func(it storedItemOut) bool { return strings.Contains(it.Text, "safer") }) == nil {
		t.Fatalf("fallback notice missing")
	}
	// API validation.
	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"providerId": "nope", "cwd": h.cwd}, 400},
		{map[string]any{"providerId": "fake", "cwd": "relative"}, 400},
		{map[string]any{"providerId": "fake", "cwd": h.cwd + "/missing"}, 400},
		{map[string]any{"providerId": "missing", "cwd": h.cwd}, 409},
		{map[string]any{"providerId": "fake", "cwd": h.cwd, "prompt": strings.Repeat("x", maxPromptBytes+1)}, 413},
	} {
		if code, out := h.do("POST", "/sessions", c.body); code != c.code {
			t.Fatalf("%v: %d %v", c.body["providerId"], code, out)
		}
	}
	if code, _ := h.do("POST", "/sessions/nope/prompt", map[string]string{"text": "x"}); code != 404 {
		t.Fatal("unknown session")
	}
	if err := os.Mkdir(h.cwd+"/sub", 0o700); err != nil {
		t.Fatal(err)
	}
	code, out := h.do("GET", "/dirs", nil)
	if code != 200 || out["path"] != h.cwd || len(out["directories"].([]any)) != 1 || out["directories"].([]any)[0] != "sub" {
		t.Fatalf("dirs: %d %v", code, out)
	}
}

func TestJournalSinceAndRestartLoad(t *testing.T) {
	state := t.TempDir()
	h := newHarness(t, state)
	id := h.create("hello", "")
	s1 := h.waitSnap(id, "first turn", idle)
	h.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain"})
	h.waitSnap(id, "second turn", func(s snap) bool { return idle(s) && len(s.Items) > len(s1.Items) })
	part := h.snapshot(id, s1.Seq)
	if !part.Partial || len(part.Items) != 2 || part.Items[0].Text != "plain" || part.Items[1].Markdown != "ok" {
		t.Fatalf("partial replay: %+v", part)
	}
	if full := h.snapshot(id, 0); full.Partial || len(full.Items) != len(s1.Items)+2 {
		t.Fatalf("full replay: %d items", len(full.Items))
	}
	before := h.snapshot(id, 0)
	h.srv.Close()
	h.m.Close()

	// Restart: history is back, the session is resumable (loadSession), and session/load's
	// replay does not duplicate history.
	h2 := newHarness(t, state)
	s := h2.snapshot(id, 0)
	if s.Summary.Status != "idle" || len(s.Items) != len(before.Items) || s.Seq < before.Seq {
		t.Fatalf("after restart: status %s, %d items (was %d), seq %d (was %d)", s.Summary.Status, len(s.Items), len(before.Items), s.Seq, before.Seq)
	}
	h2.do("POST", "/sessions/"+id+"/prompt", map[string]string{"text": "plain again"})
	s = h2.waitSnap(id, "resumed turn", func(s snap) bool { return idle(s) && len(s.Items) == len(before.Items)+2 })
	if find(s.Items, func(it storedItemOut) bool { return it.Markdown == "old answer" }) != nil {
		t.Fatal("session/load replay duplicated history")
	}
	// Ending keeps history.
	if code, _ := h2.do("DELETE", "/sessions/"+id, nil); code != 200 {
		t.Fatal("delete")
	}
	if s := h2.snapshot(id, 0); s.Summary.Status != "ended" || len(s.Items) == 0 {
		t.Fatalf("ended: %+v", s.Summary)
	}
}

func TestSignInRequired(t *testing.T) {
	h := newHarness(t, "", agenttest.AuthEnvVar+"=1")
	id := h.create("hello", "")
	s := h.waitSnap(id, "auth error", func(s snap) bool { return s.Summary.Status == "error" })
	if find(s.Items, func(it storedItemOut) bool {
		return strings.Contains(it.Text, "Sign in required") && strings.Contains(it.Text, "Fake login")
	}) == nil {
		t.Fatalf("sign-in notice: %+v", s.Items)
	}
	_, out := h.do("GET", "/providers", nil)
	fake := out["providers"].([]any)[0].(map[string]any)
	if fake["ready"] != false || !strings.Contains(fake["message"].(string), "Sign in required") {
		t.Fatalf("provider: %v", fake)
	}
}

func TestSessionListStream(t *testing.T) {
	h := newHarness(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.srv.URL, "http")+"/agents/v1/events?since=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	read := func() (int64, []Summary) {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ev struct {
			Type     string    `json:"type"`
			Seq      int64     `json:"seq"`
			Sessions []Summary `json:"sessions"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Type != "sessions" {
			t.Fatalf("frame: %s", b)
		}
		return ev.Seq, ev.Sessions
	}
	seq, list := read()
	if len(list) != 0 {
		t.Fatalf("initial list: %v", list)
	}
	h.create("plain", "")
	for {
		n, l := read()
		if n <= seq {
			t.Fatalf("list seq %d after %d", n, seq)
		}
		seq = n
		if len(l) == 1 && l[0].Status == "idle" {
			break
		}
	}
}

func TestLiveSessionLimit(t *testing.T) {
	h := newHarness(t, "")
	var ids []string
	for i := 0; i < maxLiveSessions; i++ {
		ids = append(ids, h.create("slow", ""))
	}
	if code, out := h.do("POST", "/sessions", map[string]any{"providerId": "fake", "cwd": h.cwd, "prompt": "x"}); code != 429 {
		t.Fatalf("ninth session: %d %v", code, out)
	}
	h.do("DELETE", "/sessions/"+ids[0], nil)
	for i := 0; ; i++ {
		code, out := h.do("POST", "/sessions", map[string]any{"providerId": "fake", "cwd": h.cwd, "prompt": "plain"})
		if code == 200 {
			break
		}
		if i > 50 {
			t.Fatalf("after ending one: %d %v", code, out)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestModeMapping(t *testing.T) {
	m := func(pairs ...string) []acpMode {
		var out []acpMode
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, acpMode{ID: pairs[i], Name: pairs[i+1]})
		}
		return out
	}
	cases := []struct {
		name  string
		modes []acpMode
		want  map[string][2]string // ui → agent mode, effective ui
	}{
		{"qwen", m("plan", "Plan", "default", "Default", "auto-edit", "Auto Edit", "auto", "Auto", "yolo", "YOLO"), map[string][2]string{
			"approval-required": {"default", "approval-required"}, "auto-accept-edits": {"auto-edit", "auto-accept-edits"},
			"auto": {"auto", "auto"}, "full-access": {"yolo", "full-access"}}},
		{"claude", m("default", "Always Ask", "acceptEdits", "Accept Edits", "plan", "Plan Mode", "dontAsk", "Don't Ask", "bypassPermissions", "Bypass Permissions"), map[string][2]string{
			"approval-required": {"default", "approval-required"}, "auto-accept-edits": {"acceptEdits", "auto-accept-edits"},
			"auto": {"acceptEdits", "auto-accept-edits"}, "full-access": {"bypassPermissions", "full-access"}}},
		{"codex", m("read-only", "Read Only", "auto", "Default", "full-access", "Full Access"), map[string][2]string{
			"approval-required": {"read-only", "approval-required"}, "auto-accept-edits": {"read-only", "approval-required"},
			"auto": {"auto", "auto"}, "full-access": {"full-access", "full-access"}}},
		{"gemini", m("default", "Default", "autoEdit", "Auto Edit", "yolo", "YOLO"), map[string][2]string{
			"approval-required": {"default", "approval-required"}, "auto-accept-edits": {"autoEdit", "auto-accept-edits"},
			"auto": {"autoEdit", "auto-accept-edits"}, "full-access": {"yolo", "full-access"}}},
		{"plan-only", m("plan", "Plan"), map[string][2]string{"full-access": {"", ""}}},
	}
	for _, c := range cases {
		for ui, want := range c.want {
			agent, eff := mapMode(ui, c.modes)
			if agent != want[0] || eff != want[1] {
				t.Errorf("%s %s: got %q/%q want %v", c.name, ui, agent, eff, want)
			}
		}
	}
	if got := uiModeFor("yolo", cases[0].modes); got != "full-access" {
		t.Errorf("reverse yolo: %q", got)
	}
	if got := uiModeFor("plan", cases[0].modes); got != "" {
		t.Errorf("reverse plan: %q", got)
	}
}

func TestUnifiedDiff(t *testing.T) {
	old := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n"
	nu := "1\n2\nthree\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve\n13\n"
	got := unifiedDiff("/w/f.txt", &old, nu)
	want := "--- a/w/f.txt\n+++ b/w/f.txt\n" +
		"@@ -1,6 +1,6 @@\n 1\n 2\n-3\n+three\n 4\n 5\n 6\n" +
		"@@ -9,4 +9,5 @@\n 9\n 10\n 11\n-12\n+twelve\n+13\n"
	if got != want {
		t.Fatalf("diff:\n%s\nwant:\n%s", got, want)
	}
	if got := unifiedDiff("/n.txt", nil, "a\nb\n"); got != "--- /dev/null\n+++ b/n.txt\n@@ -0,0 +1,2 @@\n+a\n+b\n" {
		t.Fatalf("new file diff:\n%s", got)
	}
	// Close changes merge into one hunk.
	o2, n2 := "a\nb\nc\nd\ne\nf\ng\nh\n", "A\nb\nc\nd\ne\nf\ng\nH\n"
	if got := unifiedDiff("x", &o2, n2); strings.Count(got, "@@ -") != 1 {
		t.Fatalf("merged hunks:\n%s", got)
	}
}
