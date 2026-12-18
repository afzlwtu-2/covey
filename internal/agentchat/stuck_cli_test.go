// Tests the repeated-failure check for agent CLIs in a terminal: the third identical failure tells the agent, later ones again, a success clears it, and the benchmark counts it.
package agentchat

import (
	"strings"
	"testing"
)

func TestTerminalAgentToldWhenItRepeatsAFailure(t *testing.T) {
	m, _ := newTestManager(t)
	clock := int64(1_000)
	m.stuckClock = func() int64 { clock += 1000; return clock }
	call := func(failed bool, out string) CLIStuckReply {
		return m.ObserveCLI(CLIToolCall{Agent: "claude", Session: "s1", Tool: "Bash",
			Command: "cd app && flutter test test/a_test.dart | tail -5", Failed: failed, Output: out})
	}
	fail := func(line int) CLIStuckReply {
		return call(true, "Exit code 1\n/home/x/app/test/a_test.dart:"+string(rune('0'+line))+"2: Expected: 3 Actual: 4\nSome tests failed.")
	}
	if r := fail(1); r.Note != "" {
		t.Fatal("told after one failure")
	}
	if r := fail(2); r.Note != "" {
		t.Fatal("told after two failures")
	}
	r := fail(3)
	if r.Stuck == nil || r.Stuck.Count != 3 || !strings.Contains(r.Note, "3 times") || !strings.Contains(r.Stuck.Tool, "flutter test") {
		t.Fatalf("third failure: %+v", r)
	}
	if r := fail(4); r.Stuck == nil || r.Stuck.Count != 4 || r.Note == "" {
		t.Fatalf("a fourth attempt is told again: %+v", r)
	}
	rep := m.StuckReport()
	if len(rep.Recent) != 1 || rep.Recent[0].Provider != "claude" || rep.Recent[0].Count != 3 {
		t.Fatalf("benchmark records one stuck event: %+v", rep.Recent)
	}
	// It works now: the count starts again.
	if r := call(false, ""); r.Note != "" {
		t.Fatalf("success: %+v", r)
	}
	if r := fail(5); r.Note != "" {
		t.Fatalf("after a success one failure is not stuck: %+v", r)
	}
	// Another terminal session has its own count.
	if r := m.ObserveCLI(CLIToolCall{Agent: "claude", Session: "s2", Tool: "Bash", Command: "flutter test",
		Failed: true, Output: "Expected: 3 Actual: 4"}); r.Note != "" {
		t.Fatal("sessions share counts")
	}
}

func TestTerminalAgentGrepAndSleepNeverStuck(t *testing.T) {
	m, _ := newTestManager(t)
	for i := 0; i < 6; i++ {
		if r := m.ObserveCLI(CLIToolCall{Agent: "claude", Session: "g", Tool: "Bash", Command: "grep -rn foo .", Failed: true, Output: "Exit code 1"}); r.Note != "" {
			t.Fatal("grep finding nothing marked stuck")
		}
		if r := m.ObserveCLI(CLIToolCall{Agent: "claude", Session: "g", Tool: "Bash", Command: "sleep 30; curl -sf localhost:8080", Failed: true, Output: "Exit code 7\ncurl: (7) Failed to connect"}); r.Note != "" {
			t.Fatal("a polling command marked stuck")
		}
	}
}
