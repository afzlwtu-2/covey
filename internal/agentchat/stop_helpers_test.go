// Tests for stopping a turn while helpers work: Stop spares them, Retry now sends the request again, Stop everything ends all.
package agentchat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// answeringStdin records what Covey writes and answers each control request at once.
type answeringStdin struct {
	stdinRecorder
	d *claudeDriver
}

func (w *answeringStdin) Write(p []byte) (int, error) {
	n, err := w.stdinRecorder.Write(p)
	var l struct {
		Type string `json:"type"`
		ID   string `json:"request_id"`
	}
	if json.Unmarshal(p, &l) == nil && l.Type == "control_request" {
		go w.d.handle(claudeLine{Type: "control_response", Response: json.RawMessage(`{"subtype":"success","request_id":"` + l.ID + `","response":{}}`)})
	}
	return n, err
}

func stopTestChat(t *testing.T) (*Manager, *Session, *claudeDriver, *answeringStdin) {
	t.Helper()
	m, s, d, _ := queueTestChat(t)
	m.State, m.OperatorNotes = t.TempDir(), func() bool { return false }
	in := &answeringStdin{d: d}
	d.stdin, d.bgTasks = in, map[string]BackgroundTask{}
	feedClaude(t, d, `{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","description":"run tests","task_type":"local_bash","is_backgrounded":true}`)
	feedClaude(t, d, `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"},{"task_id":"a1","task_type":"local_agent","description":"Review the map"}]}`)
	tasks := s.Info().BackgroundTasks
	if len(tasks) != 2 || tasks[0].Kind != TaskShell || tasks[1].Kind != TaskHelper || tasks[1].Name != "Review the map" {
		t.Fatalf("background tasks: %+v", tasks)
	}
	return m, s, d, in
}

func TestRetryNowSendsAStuckRequestAgainAndKeepsHelpers(t *testing.T) {
	m, s, d, in := stopTestChat(t)
	d.mu.Lock()
	d.heard = time.Now().Add(-5 * time.Minute)
	d.mu.Unlock()
	feedClaude(t, d, `{"type":"system","subtype":"api_retry","attempt":2,"max_retries":10,"retry_delay_ms":1000,"error_status":null,"error":"unknown"}`)
	if why := s.Info().AgentRetryWhy; why != "no answer from the service" {
		t.Fatalf("a request that waited five minutes is called %q", why)
	}
	if _, err := m.RetryNow("q"); err != nil {
		t.Fatal(err)
	}
	if got := in.String(); !strings.Contains(got, `"interrupt"`) || strings.Contains(got, "stop_task") {
		t.Fatalf("sent %s", got)
	}
	feedClaude(t, d, `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["Request was aborted"]}`)
	waitUntil(t, func() bool { return strings.Contains(in.String(), `"text":"continue`) })
	if i := s.Info(); i.Background != 2 || i.AgentRetry != 0 || i.LostWork != nil {
		t.Fatalf("after Retry now: %+v", i)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items {
		if it.Kind == KindError {
			t.Fatalf("the ended request shows as an error: %s", it.Text)
		}
	}
}

func TestSilentAPIIsNotCalledALostConnection(t *testing.T) {
	_, s, d, in := stopTestChat(t)
	for n := range 3 {
		d.mu.Lock()
		d.heard = time.Now().Add(-5 * time.Minute)
		d.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"type": "system", "subtype": "api_retry", "attempt": n + 1, "max_retries": 10, "error_status": nil})
		feedClaude(t, d, string(b))
	}
	waitUntil(t, func() bool { return strings.Contains(in.String(), `"interrupt"`) })
	d.mu.Lock()
	why := d.netFail
	d.mu.Unlock()
	if !strings.HasPrefix(why, "Request timed out") || !isTransientError(why) || s.Info().Background != 2 {
		t.Fatalf("%q", why)
	}
}

func TestStopSparesHelpersAndStopAllEndsThem(t *testing.T) {
	m, s, d, in := stopTestChat(t)
	if err := m.Cancel("q"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(in.String(), "stop_task") {
		t.Fatal("Stop also stopped a helper")
	}
	if _, err := m.StopTask("q", "gone"); err == nil {
		t.Fatal("stopped a task that does not run")
	}
	if _, err := m.StopTask("q", "b1"); err != nil || !strings.Contains(in.String(), `"task_id":"b1"`) {
		t.Fatalf("one task: %v %s", err, in.String())
	}
	feedClaude(t, d, `{"type":"result","subtype":"error_during_execution"}`)
	before := len(in.String())
	if err := m.StopAll("q"); err != nil {
		t.Fatal(err)
	}
	sent := in.String()[before:]
	if a, b := strings.Index(sent, `"a1"`), strings.Index(sent, `"b1"`); a < 0 || b < a || strings.Contains(sent, `"interrupt"`) {
		t.Fatalf("helpers stop first, and no turn runs to interrupt: %s", sent)
	}
	lw := s.Info().LostWork
	if lw == nil || !lw.ByOwner || lw.Count != 2 {
		t.Fatalf("lost work: %+v", lw)
	}
	s.mu.Lock()
	cancelled := s.cancelled
	s.mu.Unlock()
	if cancelled {
		t.Fatal("stopping an idle chat marks its next turn as cancelled")
	}
	// The next message tells the agent, so "continue" covers the helpers.
	if err := m.Prompt("q", "continue"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		return strings.Contains(in.String(), "Review the map") && strings.Contains(in.String(), "explicit")
	})
}
