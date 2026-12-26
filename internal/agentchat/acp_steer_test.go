// Tests agy ACP concurrent session/prompt mid-turn steering and all three wire quirks (early P1 resolution, permission guard + post-answer flush, lingering P2 completion).
package agentchat

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"
)

type fakeACPServer struct {
	mu       sync.Mutex
	in       *io.PipeReader
	out      *io.PipeWriter
	prompts  []json.RawMessage
	onPrompt func(id json.RawMessage, text string, index int)
	onReply  func(id string, result json.RawMessage)
	closed   chan struct{}
}

func startFakeACP(t *testing.T, id string) (*Manager, *Session, *acpDriver, *fakeACPServer) {
	t.Helper()
	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()
	t.Cleanup(func() {
		_ = clientR.Close()
		_ = serverW.Close()
		_ = serverR.Close()
		_ = clientW.Close()
	})

	home := t.TempDir() // never this computer's own Agent Hub
	m := NewManager(t.TempDir(), &Launcher{Env: func() []string { return []string{"HOME=" + home} }, Shell: "/bin/sh"})
	info := Info{ID: id, Provider: "agy", ProviderName: "Antigravity", Cwd: t.TempDir(), Status: StatusIdle, Live: true}
	s := newSession(m, info)
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()

	drv := newACPDriver(m, s, Provider{ID: "agy", Name: "Antigravity", Protocol: ProtoACP})
	drv.steerAckWait = 40 * time.Millisecond
	drv.sessionID = "sess-1"
	drv.rpc = newRPCConn(clientR, clientW, drv.onRequest, drv.onNotify)
	t.Cleanup(func() { close(drv.closed) })
	s.mu.Lock()
	s.drv = drv
	s.mu.Unlock()

	srv := &fakeACPServer{in: serverR, out: serverW, closed: make(chan struct{})}
	go func() {
		defer close(srv.closed)
		sc := bufio.NewScanner(srv.in)
		for sc.Scan() {
			var msg rpcMessage
			if json.Unmarshal(sc.Bytes(), &msg) != nil {
				continue
			}
			if msg.Method == "session/prompt" {
				var p struct {
					Prompt []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				txt := ""
				if len(p.Prompt) > 0 {
					txt = p.Prompt[0].Text
				}
				srv.mu.Lock()
				srv.prompts = append(srv.prompts, msg.ID)
				idx := len(srv.prompts)
				fn := srv.onPrompt
				srv.mu.Unlock()
				if fn != nil {
					go fn(msg.ID, txt, idx)
				}
			} else if msg.Method == "" && len(msg.ID) > 0 {
				srv.mu.Lock()
				fn := srv.onReply
				srv.mu.Unlock()
				if fn != nil {
					go fn(string(msg.ID), msg.Result)
				}
			}
		}
	}()
	return m, s, drv, srv
}

func (f *fakeACPServer) send(v any) {
	b, _ := json.Marshal(v)
	b = append(b, '\n')
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = f.out.Write(b)
}

func (f *fakeACPServer) sendChunk(text string) {
	f.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]string{"type": "text", "text": text},
			},
		},
	})
}

func (f *fakeACPServer) replyPrompt(id json.RawMessage, stopReason string, rpcErr *rpcError) {
	resp := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		resp["error"] = rpcErr
	} else {
		resp["result"] = map[string]any{"stopReason": stopReason}
	}
	f.send(resp)
}

func TestACPSteerEarlyP1ResolutionAndSteeredCompletion(t *testing.T) {
	m, s, drv, srv := startFakeACP(t, "c-early")
	p1Ready := make(chan json.RawMessage, 1)
	p2Ready := make(chan json.RawMessage, 1)
	srv.onPrompt = func(id json.RawMessage, text string, index int) {
		if index == 1 {
			srv.sendChunk("Working on P1... ")
			p1Ready <- id
			return
		}
		// Quirk 1: agy resolves P1 immediately upon accepting P2 while trailing chunks keep streaming.
		p1 := <-p1Ready
		srv.replyPrompt(p1, "end_turn", nil)
		srv.sendChunk("trailing P1 chunk. ")
		srv.sendChunk("Absorbed P2: " + text)
		p2Ready <- id
	}

	s.setStatus(StatusWorking, "Working")
	if err := drv.prompt(t.Context(), "first task"); err != nil {
		t.Fatal(err)
	}
	// Wait until P1 is in flight and streamed its first chunk.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.items)
		s.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Steer mid-turn with P2.
	if err := m.Prompt(s.Info().ID, "change plan"); err != nil {
		t.Fatal(err)
	}
	p2ID := <-p2Ready
	time.Sleep(40 * time.Millisecond)

	// Turn must still be working after P1's early resolution while P2 is open.
	if st := s.Info().Status; st != StatusWorking {
		t.Fatalf("status after early P1 resolution = %q, want %q", st, StatusWorking)
	}
	if q := s.Info().Queued; q != 0 {
		t.Fatalf("expected P2 steered (Queued=0), got %d", q)
	}

	// Resolving P2 finishes the turn cleanly.
	srv.replyPrompt(p2ID, "end_turn", nil)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Status != StatusIdle {
		time.Sleep(10 * time.Millisecond)
	}
	if st := s.Info().Status; st != StatusIdle {
		t.Fatalf("final status = %q, want %q", st, StatusIdle)
	}
}

func TestACPSteerQueuesDuringPermissionAndFlushesOnAnswer(t *testing.T) {
	m, s, drv, srv := startFakeACP(t, "c-perm")
	p2Got := make(chan string, 1)
	p1Ready := make(chan json.RawMessage, 1)
	p2Ready := make(chan json.RawMessage, 1)
	srv.onPrompt = func(id json.RawMessage, text string, index int) {
		if index == 1 {
			p1Ready <- id
			// Pause P1 on a permission request.
			srv.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      99,
				"method":  "session/request_permission",
				"params": map[string]any{
					"toolCall": map[string]any{"toolCallId": "tc1", "title": "Run shell"},
					"options":  []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
				},
			})
			return
		}
		p2Ready <- id
		p2Got <- text
	}

	s.setStatus(StatusWorking, "Working")
	if err := drv.prompt(t.Context(), "first task"); err != nil {
		t.Fatal(err)
	}
	// Wait until StatusWaiting with an open permission request.
	var reqID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, it := range s.items {
			if it.Request != nil && it.Request.State == "open" {
				reqID = it.ID
			}
		}
		s.mu.Unlock()
		if reqID != "" && s.Info().Status == StatusWaiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("permission request never opened")
	}

	// Quirk 2: Sending P2 while permission is pending must queue it instead of sending session/prompt.
	if err := m.Prompt(s.Info().ID, "after permission"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Queued == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if s.Info().Queued != 1 {
		t.Fatalf("expected Queued=1 while waiting on permission, got %d", s.Info().Queued)
	}
	select {
	case txt := <-p2Got:
		t.Fatalf("unexpected concurrent prompt while permission open: %q", txt)
	case <-time.After(60 * time.Millisecond):
	}

	// Answering the permission must automatically flush & steer P2 into the running turn.
	if err := m.Answer(s.Info().ID, Answer{Request: reqID, Choice: "allow"}); err != nil {
		t.Fatal(err)
	}
	select {
	case txt := <-p2Got:
		if txt != "after permission" {
			t.Fatalf("steered text = %q, want %q", txt, "after permission")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued message was not steered after answering permission")
	}
	srv.replyPrompt(<-p1Ready, "end_turn", nil)
	srv.replyPrompt(<-p2Ready, "end_turn", nil)
}

func TestACPSteerCompletesWhenSecondRPCLingers(t *testing.T) {
	m, s, drv, srv := startFakeACP(t, "c-linger")
	drv.steerAckWait = 30 * time.Millisecond
	drv.steerIdleTimeout = 80 * time.Millisecond
	p1Ready := make(chan json.RawMessage, 1)
	srv.onPrompt = func(id json.RawMessage, text string, index int) {
		if index == 1 {
			p1Ready <- id
			return
		}
		// Quirk 3: P1 resolves, P2 streams final assistant text, and P2's RPC stays open forever.
		srv.replyPrompt(<-p1Ready, "end_turn", nil)
		srv.sendChunk("All done with your steered change.")
	}

	s.setStatus(StatusWorking, "Working")
	if err := drv.prompt(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := m.Prompt(s.Info().ID, "steer me"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Status != StatusIdle {
		time.Sleep(15 * time.Millisecond)
	}
	if st := s.Info().Status; st != StatusIdle {
		t.Fatalf("expected steered turn with lingering P2 RPC to return to idle, got %q", st)
	}
}

func (f *fakeACPServer) sendToolCall(id, title, status string) {
	f.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    id,
				"title":         title,
				"kind":          "execute",
				"status":        status,
			},
		},
	})
}

func TestACPSteerToolPauseDoesNotEndTurnEarly(t *testing.T) {
	m, s, drv, srv := startFakeACP(t, "c-tool-pause")
	drv.steerAckWait = 30 * time.Millisecond
	drv.steerIdleTimeout = 80 * time.Millisecond
	p1Ready := make(chan json.RawMessage, 1)
	p2Ready := make(chan json.RawMessage, 1)
	srv.onPrompt = func(id json.RawMessage, text string, index int) {
		if index == 1 {
			p1Ready <- id
			return
		}
		srv.replyPrompt(<-p1Ready, "end_turn", nil)
		// Progress text before a tool batch, then a completed tool, then a pause longer than steerIdleTimeout.
		srv.sendChunk("Checking files now.")
		srv.sendToolCall("tc-1", "Run tests", "in_progress")
		srv.sendToolCall("tc-1", "Run tests", "completed")
		p2Ready <- id
	}

	s.setStatus(StatusWorking, "Working")
	if err := drv.prompt(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := m.Prompt(s.Info().ID, "also check calls"); err != nil {
		t.Fatal(err)
	}
	p2ID := <-p2Ready

	// Wait longer than steerIdleTimeout after the tool completed; turn must stay working
	// because endText() cleared curKind and the tool cleared sawPostSteerText.
	time.Sleep(150 * time.Millisecond)
	if st := s.Info().Status; st != StatusWorking {
		t.Fatalf("status after post-tool pause = %q, want %q", st, StatusWorking)
	}

	srv.sendChunk("All checks passed.")
	srv.replyPrompt(p2ID, "end_turn", nil)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Status != StatusIdle {
		time.Sleep(10 * time.Millisecond)
	}
	if st := s.Info().Status; st != StatusIdle {
		t.Fatalf("final status = %q, want %q", st, StatusIdle)
	}
}

func TestACPSteerRevivesWorkingIfStreamingResumesAfterIdleTimeout(t *testing.T) {
	m, s, drv, srv := startFakeACP(t, "c-revive")
	drv.steerAckWait = 30 * time.Millisecond
	drv.steerIdleTimeout = 80 * time.Millisecond
	var mu sync.Mutex
	finishedAlerts := 0
	m.OnAttention = func(a Attention) {
		if a.Body == "Finished" {
			mu.Lock()
			finishedAlerts++
			mu.Unlock()
		}
	}
	p1Ready := make(chan json.RawMessage, 1)
	p2Ready := make(chan json.RawMessage, 1)
	srv.onPrompt = func(id json.RawMessage, text string, index int) {
		if index == 1 {
			p1Ready <- id
			return
		}
		srv.replyPrompt(<-p1Ready, "end_turn", nil)
		// Emit a progress sentence and pause > steerIdleTimeout before the next tool arrives.
		srv.sendChunk("Preparing edits now.")
		p2Ready <- id
	}

	s.setStatus(StatusWorking, "Working")
	if err := drv.prompt(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := m.Prompt(s.Info().ID, "launch subagents"); err != nil {
		t.Fatal(err)
	}
	p2ID := <-p2Ready

	// Wait until watchSteerIdle marks the chat idle during the long pause after text.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Status != StatusIdle {
		time.Sleep(10 * time.Millisecond)
	}
	if st := s.Info().Status; st != StatusIdle {
		t.Fatalf("expected idle after long text pause, got %q", st)
	}

	// Now agy resumes work on the still-open P2 RPC: status and turn_started must revive.
	srv.sendToolCall("tc-2", "Edit app/lib/main.dart", "in_progress")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Status != StatusWorking {
		time.Sleep(10 * time.Millisecond)
	}
	info := s.Info()
	if info.Status != StatusWorking || info.TurnStarted == 0 || info.Activity != "Edit app/lib/main.dart" {
		t.Fatalf("resumed work not reflected in status: %+v", info)
	}

	// Complete the tool, send final text, and let watchSteerIdle finish cleanly again.
	srv.sendToolCall("tc-2", "Edit app/lib/main.dart", "completed")
	srv.sendChunk("Finished all edits.")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.Info().Status != StatusIdle {
		time.Sleep(10 * time.Millisecond)
	}
	if st := s.Info().Status; st != StatusIdle {
		t.Fatalf("status after resumed final text = %q, want %q", st, StatusIdle)
	}

	mu.Lock()
	alertsBeforeRPCClose := finishedAlerts
	mu.Unlock()

	// When the lingering P2 RPC later resolves cleanly, it must not fire a duplicate Finished alert.
	srv.replyPrompt(p2ID, "end_turn", nil)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	alertsAfterRPCClose := finishedAlerts
	mu.Unlock()
	if alertsAfterRPCClose != alertsBeforeRPCClose {
		t.Fatalf("duplicate finished alert on late P2 return: before=%d after=%d", alertsBeforeRPCClose, alertsAfterRPCClose)
	}
}
