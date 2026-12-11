// Tests for messages sent while a turn runs: Claude Code gets them at its next tool call and they stay editable until then, slash commands wait for the turn's end, /usage output stays in columns.
package agentchat

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type stdinRecorder struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (r *stdinRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}
func (r *stdinRecorder) Close() error { return nil }
func (r *stdinRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func queueTestChat(t *testing.T) (*Manager, *Session, *claudeDriver, *stdinRecorder) {
	t.Helper()
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "q", Status: StatusWorking, Live: true})
	s.dir = t.TempDir()
	in := &stdinRecorder{}
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}, closed: make(chan struct{}), stdin: in,
		waiting: map[string]chan claudeControl{}, requests: map[string]claudeRequest{}, tools: map[string]string{},
		blocks: map[int]string{}, streamed: map[string]bool{}}
	s.drv = d
	m.sessions = map[string]*Session{"q": s}
	return m, s, d, in
}

func feedClaude(t *testing.T, d *claudeDriver, line string) {
	t.Helper()
	var l claudeLine
	if err := json.Unmarshal([]byte(line), &l); err != nil {
		t.Fatal(err)
	}
	d.handle(l)
}

func TestClaudeQueuedMessagesStayEditableUntilTheNextToolCall(t *testing.T) {
	m, s, d, in := queueTestChat(t)
	send := func(text string) string {
		id := "u-" + newID()
		s.upsert(Item{ID: id, Kind: KindUser, Text: text})
		m.sendLive(s, queuedMsg{text: text, item: id}, false)
		return id
	}
	plain := send("also check the logs")
	usage := send("/usage")
	if in.String() != "" {
		t.Fatalf("sent to Claude before a tool call: %q", in.String())
	}
	if it, _ := s.item(plain); !it.Queued || s.Info().Queued != 2 {
		t.Fatalf("not queued: %+v %d", it, s.Info().Queued)
	}
	// Edited while it waits.
	if _, err := m.EditQueued("q", plain, "also check the error logs", false, false); err != nil {
		t.Fatal(err)
	}
	// Claude starts a tool call: the plain message goes to it, the slash command keeps waiting.
	feedClaude(t, d, `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls"}}]}}`)
	if got := in.String(); !strings.Contains(got, "also check the error logs") || strings.Contains(got, "/usage") {
		t.Fatalf("stdin %q", got)
	}
	if _, err := m.EditQueued("q", plain, "too late", false, false); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("edited a message Claude has: %v", err)
	}
	if it, _ := s.item(plain); !it.Queued {
		t.Fatal("handed over but shown as read")
	}
	// Claude reads it at the tool result and replays it: it moves to where Claude read it.
	feedClaude(t, d, `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m2","content":[{"type":"text","text":"listing"}]}}`)
	feedClaude(t, d, `{"type":"user","isReplay":true,"message":{"role":"user","content":[{"type":"text","text":"also check the error logs"}]}}`)
	s.mu.Lock()
	last := s.items[len(s.items)-1].ID
	s.mu.Unlock()
	if it, _ := s.item(plain); it.Queued || last != plain {
		t.Fatalf("read message: queued=%v last=%s", it.Queued, last)
	}
	// The slash command can be withdrawn.
	if _, err := m.EditQueued("q", usage, "", true, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.item(usage); ok || s.Info().Queued != 0 {
		t.Fatal("withdrawn message still there")
	}
}

func TestSlashCommandsWaitForTheTurnAndGoAlone(t *testing.T) {
	m, s, d, in := queueTestChat(t)
	for _, text := range []string{"/usage", "first", "second"} {
		id := "u-" + newID()
		s.upsert(Item{ID: id, Kind: KindUser, Text: text})
		s.modify(id, func(it *Item) { it.Queued = true })
		s.queue = append(s.queue, queuedMsg{text: text, item: id})
	}
	_ = d
	if !m.sendQueued(s) {
		t.Fatal("nothing sent")
	}
	waitUntil(t, func() bool { return strings.Contains(in.String(), "/usage") })
	if strings.Contains(in.String(), "first") || len(s.queue) != 2 {
		t.Fatalf("the slash command went with other messages: %q", in.String())
	}
	in.mu.Lock()
	in.buf.Reset()
	in.mu.Unlock()
	m.sendQueued(s)
	waitUntil(t, func() bool { return strings.Contains(in.String(), `first\n\nsecond`) })
}

func TestClaudeFollowsUpMessagesReadBeforeAnInterrupt(t *testing.T) {
	m, s, d, _ := queueTestChat(t)
	id := "u-" + newID()
	s.upsert(Item{ID: id, Kind: KindUser, Text: "do this instead"})
	m.sendLive(s, queuedMsg{text: "do this instead", item: id}, false)
	feedClaude(t, d, `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"sleep 100"}}]}}`)
	// Claude Code reads the message, then the interrupt ends the turn: it answers next.
	feedClaude(t, d, `{"type":"user","isReplay":true,"message":{"role":"user","content":[{"type":"text","text":"do this instead"}]}}`)
	feedClaude(t, d, `{"type":"result","subtype":"error_during_execution","is_error":true}`)
	if i := s.Info(); i.Status != StatusWorking {
		t.Fatalf("status %s after a turn with a message to answer", i.Status)
	}
	feedClaude(t, d, `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m3","content":[{"type":"text","text":"ok"}]}}`)
	feedClaude(t, d, `{"type":"result","subtype":"success"}`)
	if i := s.Info(); i.Status != StatusIdle {
		t.Fatalf("status %s at the end", i.Status)
	}
}

func TestClaudeLocalCommandOutputKeepsItsColumns(t *testing.T) {
	_, s, d, _ := queueTestChat(t)
	feedClaude(t, d, `{"type":"assistant","local_command_run":true,"parent_tool_use_id":null,"message":{"id":"x","model":"<synthetic>","content":[{"type":"text","text":"Estimated cost:        $7.46\nTotal duration (API):  13m 30s"}]}}`)
	s.mu.Lock()
	text := s.items[len(s.items)-1].Text
	s.mu.Unlock()
	if !strings.HasPrefix(text, "```text\nEstimated cost:        $7.46\n") || !strings.HasSuffix(text, "\n```") {
		t.Fatalf("text %q", text)
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}
