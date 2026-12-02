package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveAgent runs one real agent over ACP: COVEY_ACP_LIVE=<provider id> (qwen, claude,
// codex, gemini, agy). It spends one prompt, or two with COVEY_ACP_LIVE_RESUME=1 (the second
// after a manager restart, through session/load). COVEY_ACP_LIVE_PATH is prepended to PATH
// (for adapters installed into an isolated prefix).
func TestLiveAgent(t *testing.T) {
	pid := os.Getenv("COVEY_ACP_LIVE")
	if pid == "" {
		t.Skip("set COVEY_ACP_LIVE=qwen to run against a real agent")
	}
	env := DesktopLaunchEnv()
	if extra := os.Getenv("COVEY_ACP_LIVE_PATH"); extra != "" {
		env = setEnv(env, "PATH", extra+string(os.PathListSeparator)+envValue(env, "PATH"))
	}
	state := t.TempDir()
	cwd, err := os.MkdirTemp("/tmp", "covey-acp-live-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(cwd)
	start := func() *harness {
		h := &harness{t: t, alerts: make(chan Alert, 64), dir: state, cwd: cwd}
		h.m, err = NewManager(Options{StateDir: state, Env: func() []string { return env }, Alert: func(a Alert) { h.alerts <- a }})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	report := func(h *harness, id string) snap {
		var s snap
		deadline := time.Now().Add(3 * time.Minute)
		for time.Now().Before(deadline) {
			s = h.snapshot(id, 0)
			if st := s.Summary.Status; st == "idle" || st == "error" || st == "ended" || st == "waiting" {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		for _, it := range s.Items {
			t.Logf("item %-10s %s%s%s %s", it.Kind, clipText(it.Text, 200), clipText(it.Markdown, 200), it.Title, it.Status)
		}
		t.Logf("summary: %+v (seq %d)", s.Summary, s.Seq)
		return s
	}
	h := start()
	t.Logf("providers: %+v", h.m.Providers(t.Context()))
	id, err := h.m.Create(CreateRequest{ProviderID: pid, Cwd: cwd, Prompt: "Reply with the single word: ok", Mode: "approval-required"})
	if err != nil {
		t.Fatal(err)
	}
	s := report(h, id)
	a := find(s.Items, kindIs("assistant"))
	if s.Summary.Status != "idle" || a == nil || !strings.Contains(strings.ToLower(a.Markdown), "ok") {
		t.Fatalf("first turn failed: %+v", s.Summary)
	}
	if os.Getenv("COVEY_ACP_LIVE_RESUME") != "1" {
		h.m.Close()
		return
	}
	h.m.Close()
	h = start()
	defer h.m.Close()
	if st := h.snapshot(id, 0).Summary.Status; st != "idle" {
		t.Fatalf("after restart: %s (loadSession not advertised?)", st)
	}
	if err := h.m.session(id).enqueue("Reply with the single word: ok"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	s = report(h, id)
	n := 0
	for _, it := range s.Items {
		if it.Kind == "assistant" {
			n++
		}
	}
	if s.Summary.Status != "idle" || n != 2 {
		t.Fatalf("resumed turn: status %s, %d assistant items", s.Summary.Status, n)
	}
	entries, _ := os.ReadDir(filepath.Join(state, "agents", "sessions"))
	t.Logf("sessions on disk: %d", len(entries))
}
