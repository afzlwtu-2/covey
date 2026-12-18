// Tests for the repeated-failure check: signatures, exclusions, the threshold, resets and each agent family's tool results.
package agentchat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFailureSignatureNormalises(t *testing.T) {
	same := [][2]string{
		{"internal/agentchat/accounts.go:289:10: undefined: fileExists", "internal/agentchat/accounts.go:301:4: undefined: fileExists"},
		{"--- FAIL: TestPairAndEnroll (40.48s)", "--- FAIL: TestPairAndEnroll (12.01s)"},
		{"ls: cannot access '/tmp/covey-ui.Ab12Cd/app.apk': No such file or directory", "ls: cannot access '/tmp/covey-ui.Zx98Yw/app.apk': No such file or directory"},
		{"2026-12-14T10:01:02Z dial 192.168.233.84:5555 refused after 1.5s", "2026-12-15T11:22:33Z dial 192.168.233.9:5555 refused after 30ms"},
		{"panic: worker 7f3a9c1e2b crashed", "panic: worker 0e1d2c3b4a crashed"},
	}
	for _, c := range same {
		if failureSignature("Bash: go test", c[0]) != failureSignature("Bash: go test", c[1]) {
			t.Errorf("different signatures:\n %q → %q\n %q → %q", c[0], normalizeFailure(c[0]), c[1], normalizeFailure(c[1]))
		}
	}
	differ := [][2]string{
		{"--- FAIL: TestPairAndEnroll (1s)", "--- FAIL: TestRevoke (1s)"},
		{"accounts.go:289:10: undefined: fileExists", "accounts.go:289:10: undefined: dirExists"},
	}
	for _, c := range differ {
		if failureSignature("Bash: go test", c[0]) == failureSignature("Bash: go test", c[1]) {
			t.Errorf("same signature for %q and %q", c[0], c[1])
		}
	}
	if failureSignature("Bash: go test", "boom") == failureSignature("Bash: go vet", "boom") {
		t.Error("the tool is not part of the signature")
	}
}

func TestFailureLineChoosesTheCause(t *testing.T) {
	cases := []struct {
		out     string
		command bool
		want    string
	}{
		{"Exit code 1\n=== RUN TestX\n    x_test.go:12: got 1\n--- FAIL: TestX (0.00s)\nFAIL\tcovey/x\t0.01s", true, "--- FAIL: TestX (0.00s)"},
		{"00:01 +2: loading\n00:02 +2 -1: Snap review sends a snap [E]\nSome tests failed.", true, "00:02 +2 -1: Snap review sends a snap [E]"},
		{"Traceback (most recent call last):\n  File \"x.py\", line 3, in <module>\nKeyError: 'a'\nRuntimeError: expected app traffic", true, "RuntimeError: expected app traffic"},
		{"Exit code 1\nwarning: Future versions of Flutter will fail to build\nerror: resource not found", true, "error: resource not found"},
		// grep found nothing: exit 1 and no error.
		{"Exit code 1", true, ""},
		{"Exit code 1\nREADME.md\nsrc/main.go", true, ""},
		// A tool's own failure is its message, keyword or not.
		{"wireless debugging is off on Vivo V50", false, "wireless debugging is off on Vivo V50"},
		{`{"isError":true,"error":"Timed out waiting for Flutter Driver response."}`, false, "Timed out waiting for Flutter Driver response."},
		{`{"content":[{"type":"text","text":"{\"isError\":true,\"error\":\"Timed out waiting for Flutter Driver response.\"}"}],"structuredContent":null}`, false, "Timed out waiting for Flutter Driver response."},
	}
	for _, c := range cases {
		if got := failureLine(c.out, c.command); got != c.want {
			t.Errorf("failureLine(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

func TestToolKeyNamesTheProgram(t *testing.T) {
	cases := []struct {
		tool Tool
		want string
	}{
		{Tool{Name: "Bash", Kind: "exec", Input: "cd app && flutter test --no-pub test/x_test.dart 2>&1 | tail -20"}, "Bash: flutter test"},
		{Tool{Name: "shell", Kind: "exec", Input: `/usr/bin/bash -lc 'GOFLAGS=-count=1 go test ./internal/agentchat/'`}, "shell: go test"},
		{Tool{Name: "Bash", Kind: "exec", Input: "python3 - <<'EOF'\nimport json\nprint(1)\nEOF\nls /tmp"}, "Bash: ls"},
		{Tool{Name: "Bash", Kind: "exec", Input: "python3 scripts/waydroid_e2e.py A B"}, "Bash: python3 waydroid_e2e.py"},
		{Tool{Name: "go test -race ./...", Kind: "exec"}, "Run: go test"},
		{Tool{Name: "MCP Tool flutter_driver_command", Kind: "exec"}, "flutter_driver_command"},
		{Tool{Name: "File app/lib/main.dart", Kind: "edit"}, "File"},
		{Tool{Name: "mcp__flutter__hot_reload", Kind: "other"}, "mcp__flutter__hot_reload"},
	}
	for _, c := range cases {
		if got := toolKey(&c.tool); got != c.want {
			t.Errorf("toolKey(%+v) = %q, want %q", c.tool, got, c.want)
		}
	}
}

// stuckRig is a chat whose tool calls the test runs one by one.
type stuckRig struct {
	t *testing.T
	m *Manager
	s *Session
	n int
}

func newStuckRig(t *testing.T, after *int) *stuckRig {
	t.Helper()
	m := NewManager(t.TempDir(), nil)
	if after != nil {
		if err := m.SaveSettings(Settings{StuckAfter: after}); err != nil {
			t.Fatal(err)
		}
	}
	s := newSession(m, Info{ID: "c1", Provider: "claude", Model: "opus", Effort: "high", Status: StatusWorking})
	m.sessions[s.info.ID] = s
	return &stuckRig{t: t, m: m, s: s}
}

// call runs one tool call that ends with status and output, after the previous one ended.
func (r *stuckRig) call(name, input, status, output string) {
	r.n++
	time.Sleep(2 * time.Millisecond)
	id := fmt.Sprintf("t-%d", r.n)
	r.s.upsert(Item{ID: id, Kind: KindTool, Tool: &Tool{Name: name, Kind: "exec", Input: input, Status: "running"}})
	r.s.modify(id, func(it *Item) { it.Tool.Status, it.Tool.Output = status, output })
}

func TestStuckThresholdResetAndBenchmark(t *testing.T) {
	r := newStuckRig(t, nil)
	fail := func(path string) {
		r.call("Bash", "cd /x && go test ./internal/agentchat/", "failed", "Exit code 1\n"+path+":12: got 1\n--- FAIL: TestQueue (0.02s)\nFAIL")
	}
	fail("queue_test.go")
	r.call("Read", "/x/queue.go", "done", "…")
	fail("queue_test.go")
	if r.s.Info().Stuck != nil {
		t.Fatal("stuck after two attempts")
	}
	r.call("Edit", "/x/queue.go", "done", "")
	fail("other_test.go")
	i := r.s.Info()
	if i.Stuck == nil || i.Stuck.Count != 3 || i.Stuck.Tool != "Bash: go test" || i.Stuck.Error != "--- FAIL: TestQueue (0.02s)" || i.StuckTimes != 1 {
		t.Fatalf("not stuck after three attempts: %+v (times %d)", i.Stuck, i.StuckTimes)
	}
	if i.Stuck.Model != "opus" || i.Stuck.Effort != "high" || i.Stuck.Since == 0 || i.Stuck.At == 0 {
		t.Fatalf("stuck details: %+v", i.Stuck)
	}
	fail("queue_test.go")
	if i := r.s.Info(); i.Stuck.Count != 4 || i.StuckTimes != 1 {
		t.Fatalf("a fourth attempt is the same stuck: %+v (times %d)", i.Stuck, i.StuckTimes)
	}
	// The same program passing clears it; the count starts over.
	r.call("Bash", "go test ./internal/agentchat/ 2>&1 | tail -3", "done", "ok")
	if r.s.Info().Stuck != nil {
		t.Fatal("stuck after the tests passed")
	}
	fail("queue_test.go")
	fail("queue_test.go")
	if r.s.Info().Stuck != nil {
		t.Fatal("the count did not start over after a success")
	}
	fail("queue_test.go")
	if i := r.s.Info(); i.Stuck == nil || i.StuckTimes != 2 {
		t.Fatalf("second stuck: %+v (times %d)", i.Stuck, i.StuckTimes)
	}

	rep := r.m.StuckReport()
	if rep.After != DefaultStuckAfter || len(rep.Models) != 1 || len(rep.Recent) != 2 {
		t.Fatalf("report: %+v", rep)
	}
	st := rep.Models[0]
	if st.Provider != "claude" || st.Model != "opus" || st.Effort != "high" || st.Calls != 10 || st.Failed != 7 || st.Stuck != 2 {
		t.Fatalf("benchmark: %+v", st)
	}
	r.m.saveStuck()
	b, err := os.ReadFile(filepath.Join(r.m.State, "agentchat", "stuck.json"))
	if err != nil || len(b) == 0 {
		t.Fatalf("benchmark not saved: %v", err)
	}
	again := NewManager(r.m.State, nil).StuckReport()
	if len(again.Models) != 1 || again.Models[0].Stuck != 2 {
		t.Fatalf("benchmark not loaded: %+v", again)
	}
}

func TestStuckIgnoresExpectedFailures(t *testing.T) {
	r := newStuckRig(t, nil)
	for range 5 {
		r.call("Bash", "grep -rn fileExists internal/", "failed", "Exit code 1")
		r.call("Bash", "rg -n TODO app/lib | head", "failed", "Exit code 1\napp/lib/main.dart:3: // TODO")
		r.call("Bash", "sleep 5; curl -fs http://127.0.0.1:8080/health", "failed", "Exit code 7\ncurl: (7) Failed to connect: Connection refused")
		r.call("Bash", "until adb -s x shell true; do sleep 1; done", "failed", "error: device offline")
		r.call("Bash", "flutter run -d linux", "failed", "Exit code 143\nTerminated\nerror: build interrupted")
		r.call("Bash", "rm -rf /", "declined", "The user doesn't want to proceed")
	}
	if i := r.s.Info(); i.Stuck != nil || i.StuckTimes != 0 {
		t.Fatalf("expected failures marked stuck: %+v", i.Stuck)
	}
}

func TestStuckParallelCallsAreOneAttempt(t *testing.T) {
	r := newStuckRig(t, nil)
	old := stuckClock
	defer func() { stuckClock = old }()
	now := int64(1_000_000)
	stuckClock = func() int64 { return now }
	// One message with three driver taps: all started before the first one timed out.
	batch := func(start int64, ids ...string) {
		for _, id := range ids {
			r.s.upsert(Item{ID: id, Kind: KindTool, Time: start, Tool: &Tool{Name: "mcp__flutter__flutter_driver_command", Kind: "other", Status: "running"}})
		}
		now = start + 30_000
		for _, id := range ids {
			r.s.modify(id, func(it *Item) {
				it.Tool.Status, it.Tool.Output = "failed", `{"isError":true,"error":"Timed out waiting for Flutter Driver response."}`
			})
		}
	}
	batch(1_000_000, "a1", "a2", "a3")
	batch(1_100_000, "b1", "b2")
	if r.s.Info().Stuck != nil {
		t.Fatal("two batches counted as more than two attempts")
	}
	batch(1_200_000, "c1")
	if i := r.s.Info(); i.Stuck == nil || i.Stuck.Count != 3 || i.Stuck.Error != "Timed out waiting for Flutter Driver response." {
		t.Fatalf("three attempts not stuck: %+v", i.Stuck)
	}
}

func TestStuckOffAndModelChange(t *testing.T) {
	off := 0
	r := newStuckRig(t, &off)
	for range 5 {
		r.call("Bash", "make", "failed", "make: *** [Makefile:3: build] Error 2")
	}
	if r.s.Info().Stuck != nil {
		t.Fatal("marked stuck while the check is off")
	}

	r = newStuckRig(t, nil)
	for range 3 {
		r.call("Bash", "make", "failed", "make: *** [Makefile:3: build] Error 2")
	}
	if r.s.Info().Stuck == nil {
		t.Fatal("not stuck")
	}
	effort := "max"
	if _, err := r.m.Configure("c1", ConfigRequest{Effort: &effort}); err != nil {
		t.Fatal(err)
	}
	if r.s.Info().Stuck != nil {
		t.Fatal("a stronger effort kept the old mark")
	}
	for range 2 {
		r.call("Bash", "make", "failed", "make: *** [Makefile:3: build] Error 2")
	}
	if r.s.Info().Stuck != nil {
		t.Fatal("the new effort inherited the old count")
	}
}

func TestStuckFromEachAgentFamily(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		r := newStuckRig(t, nil)
		d := newClaudeDriver(r.m, r.s, Provider{ID: "claude"})
		feed := func(line string) {
			var l claudeLine
			if err := json.Unmarshal([]byte(line), &l); err != nil {
				t.Fatal(err)
			}
			d.handle(l)
		}
		for n := range 3 {
			time.Sleep(2 * time.Millisecond)
			feed(fmt.Sprintf(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m%d","content":[{"type":"tool_use","id":"tu%d","name":"Bash","input":{"command":"cd app && flutter test test/x_test.dart"}}]}}`, n, n))
			feed(fmt.Sprintf(`{"type":"user","parent_tool_use_id":null,"message":{"content":[{"type":"tool_result","tool_use_id":"tu%d","is_error":true,"content":"Exit code 1\n00:0%d +3 -1: /home/u/app/test/x_test.dart: keeps the draft [E]\nSome tests failed."}]}}`, n, n))
		}
		if i := r.s.Info(); i.Stuck == nil || i.Stuck.Tool != "Bash: flutter test" || i.Stuck.Count != 3 {
			t.Fatalf("claude: %+v", i.Stuck)
		}
	})
	t.Run("codex", func(t *testing.T) {
		r := newStuckRig(t, nil)
		d := &codexDriver{m: r.m, s: r.s, p: Provider{ID: "codex"}}
		// Items read back on resume are history: they never ran here.
		for n := range 4 {
			d.item(json.RawMessage(fmt.Sprintf(`{"id":"h%d","type":"commandExecution","command":"go vet ./...","status":"completed","exitCode":1,"aggregatedOutput":"vet: x.go:3:1: undefined: y"}`, n)), true, true)
		}
		if r.s.Info().Stuck != nil {
			t.Fatal("history counted")
		}
		for n := range 3 {
			time.Sleep(2 * time.Millisecond)
			d.item(json.RawMessage(fmt.Sprintf(`{"id":"c%d","type":"commandExecution","command":"/usr/bin/bash -lc 'go build ./cmd/covey-core'","status":"inProgress"}`, n)), false, false)
			d.item(json.RawMessage(fmt.Sprintf(`{"id":"c%d","type":"commandExecution","command":"/usr/bin/bash -lc 'go build ./cmd/covey-core'","status":"completed","exitCode":1,"aggregatedOutput":"# covey/cmd\ncmd/covey-core/main.go:%d:2: undefined: startAgent\n"}`, n, 100+n)), true, false)
		}
		if i := r.s.Info(); i.Stuck == nil || i.Stuck.Tool != "shell: go build" || i.Stuck.Error != fmt.Sprintf("cmd/covey-core/main.go:%d:2: undefined: startAgent", 102) {
			t.Fatalf("codex: %+v", i.Stuck)
		}
	})
	t.Run("acp", func(t *testing.T) {
		r := newStuckRig(t, nil)
		d := &acpDriver{m: r.m, s: r.s, p: Provider{ID: "agy"}}
		update := func(v string) {
			d.onNotify("session/update", json.RawMessage(`{"sessionId":"s","update":`+v+`}`))
		}
		for n := range 3 {
			time.Sleep(2 * time.Millisecond)
			update(fmt.Sprintf(`{"sessionUpdate":"tool_call","toolCallId":"k%d","title":"File app/lib/main.dart","kind":"edit","status":"in_progress"}`, n))
			update(fmt.Sprintf(`{"sessionUpdate":"tool_call_update","toolCallId":"k%d","status":"failed","content":[{"type":"content","content":{"type":"text","text":"no edits were applied; fix these and send all the edits again:\n- edit %d: target content not found in the file"}}]}`, n, n+1))
		}
		if i := r.s.Info(); i.Stuck == nil || i.Stuck.Tool != "File" || i.Stuck.Count != 3 {
			t.Fatalf("acp: %+v", i.Stuck)
		}
	})
}

// steerDriver records what Covey steers into a running turn.
type steerDriver struct{ steered chan string }

func (d *steerDriver) start(context.Context) error                     { return nil }
func (d *steerDriver) prompt(context.Context, string) error            { return nil }
func (d *steerDriver) interrupt(context.Context) error                 { return nil }
func (d *steerDriver) answer(context.Context, Answer) error            { return nil }
func (d *steerDriver) configure(context.Context, string, string) error { return nil }
func (d *steerDriver) stop()                                           {}
func (d *steerDriver) done() <-chan struct{}                           { return nil }
func (d *steerDriver) steer(_ context.Context, text string) error {
	d.steered <- text
	return nil
}

func TestStuckNoteTellsTheAgentOnlyWhenOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		r := newStuckRig(t, nil)
		if err := r.m.SaveSettings(Settings{StuckNote: on}); err != nil {
			t.Fatal(err)
		}
		d := &steerDriver{steered: make(chan string, 4)}
		r.s.mu.Lock()
		r.s.drv = d
		r.s.mu.Unlock()
		for range 3 {
			r.call("Bash", "go test ./x", "failed", "--- FAIL: TestX (0.01s)")
		}
		select {
		case text := <-d.steered:
			if !on || !strings.Contains(text, "come back 3 times") || !strings.Contains(text, "--- FAIL: TestX") {
				t.Fatalf("note (on=%v): %q", on, text)
			}
		case <-time.After(300 * time.Millisecond):
			if on {
				t.Fatal("no note with the setting on")
			}
		}
	}
}
