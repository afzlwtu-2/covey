// Tests for compaction Covey starts: when a turn ends past the chat's limit (once, not again right after), and before the owner's next message, which waits for it.
package agentchat

import (
	"strings"
	"testing"
)

func TestCompactsWhenTheContextPassesTheLimit(t *testing.T) {
	m, s, d, in := queueTestChat(t)
	s.update(func(i *Info) {
		i.Commands = []Command{{Name: "compact"}}
		i.CompactAt = 97
		i.Usage = &Usage{ContextUsed: 980, ContextSize: 1000}
	})
	m.turnDone(s, "")
	waitUntil(t, func() bool { return strings.Contains(in.String(), "/compact") })
	feedClaude(t, d, `{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"manual","pre_tokens":980,"post_tokens":300}}`)
	if u := s.Info().Usage; u.ContextUsed != 300 {
		t.Fatalf("context after compacting: %d", u.ContextUsed)
	}
	in.mu.Lock()
	in.buf.Reset()
	in.mu.Unlock()
	// Even if the agent reported nothing new, no second compaction straight after.
	s.update(func(i *Info) { i.Usage.ContextUsed = 990 })
	feedClaude(t, d, `{"type":"result","subtype":"success"}`)
	if strings.Contains(in.String(), "/compact") || s.Info().Status != StatusIdle {
		t.Fatalf("compacted again: %q %s", in.String(), s.Info().Status)
	}
	var notes []string
	s.mu.Lock()
	for _, it := range s.items {
		if it.Kind == KindNotice {
			notes = append(notes, it.Text)
		}
	}
	s.mu.Unlock()
	if len(notes) != 2 || !strings.Contains(notes[0], "98% of the context is used") || !strings.Contains(notes[1], "980 → 300") {
		t.Fatalf("notices %q", notes)
	}
}

func TestCompactNextRunsBeforeTheMessage(t *testing.T) {
	m, s, d, in := queueTestChat(t)
	s.update(func(i *Info) {
		i.Status = StatusIdle
		i.Commands = []Command{{Name: "compact"}}
		i.CompactNext = true
	})
	if err := m.prompt(s, "next task", nil, false, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return strings.Contains(in.String(), "/compact") })
	if strings.Contains(in.String(), "next task") || s.Info().CompactNext {
		t.Fatalf("stdin %q compactNext %v", in.String(), s.Info().CompactNext)
	}
	feedClaude(t, d, `{"type":"result","subtype":"success"}`)
	waitUntil(t, func() bool { return strings.Contains(in.String(), "next task") })
}
