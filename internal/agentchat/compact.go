// Context compaction Covey starts itself: before the owner's next message when asked (CompactNext), or when a turn ends with the context past the chat's limit (CompactAt, e.g. 97% used is the CLI's "3% left until auto-compact"), with the agent's own /compact.
package agentchat

import (
	"fmt"
	"slices"
)

// canCompact reports whether the chat's agent compacts its context on a slash command.
func (m *Manager) canCompact(s *Session) bool { return m.compactCommand(s) != "" }

// compactCommand is the agent's command that compacts the context: compact, or compress for
// Qwen Code ("" when it has none).
func (m *Manager) compactCommand(s *Session) string {
	info := s.Info()
	if p, err := m.provider(info.Provider); err == nil && (p.Protocol == ProtoClaude || p.Protocol == ProtoCodex) {
		return "compact"
	}
	for _, name := range []string{"compact", "compress"} {
		if slices.ContainsFunc(info.Commands, func(c Command) bool { return c.Name == name }) {
			return name
		}
	}
	return ""
}

// contextPercent is how full the context is up to where the agent compacts by itself, else of
// the whole window (0 when the agent does not say), as the CLIs count "left until auto-compact".
func contextPercent(info Info) float64 {
	if info.Usage == nil || info.Usage.ContextSize <= 0 {
		return 0
	}
	limit := info.Usage.ContextSize
	if at := info.Usage.ContextCompactAt; at > 0 && at < limit {
		limit = at
	}
	return float64(info.Usage.ContextUsed) * 100 / float64(limit)
}

// compactDue says why the chat should compact before its next turn, or "".
func (m *Manager) compactDue(s *Session) string {
	info := s.Info()
	if !info.CompactNext && info.CompactAt <= 0 && info.CompactLimit <= 0 {
		return ""
	}
	if !m.canCompact(s) {
		return ""
	}
	if info.CompactNext {
		return "as you asked, before your next message"
	}
	if u := info.Usage; u != nil && info.CompactLimit > 0 && u.ContextUsed >= max(info.CompactLimit, s.compactFloor(u.ContextUsed)+1) {
		return fmt.Sprintf("%s tokens are used (your limit is %s)", shortCount(u.ContextUsed), shortCount(info.CompactLimit))
	}
	if pct := contextPercent(info); info.CompactAt > 0 && pct >= float64(info.CompactAt) {
		return fmt.Sprintf("%.0f%% of the context is used (the limit is %d%%)", pct, info.CompactAt)
	}
	return ""
}

// compactFloor is the context size a compaction for the owner's limit has to pass: when the
// last one could not get below the limit, a tenth more than it left, so a chat whose
// instructions alone fill the limit does not compact before every message.
func (s *Session) compactFloor(used int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.compacted {
		return 0
	}
	if s.compactLeft == 0 || used < s.compactLeft {
		s.compactLeft = used // the smallest reading since: an agent may report the new size late
	}
	return s.compactLeft + s.compactLeft/10
}

// startCompact runs /compact as its own turn; queued messages follow when it ends.
func (m *Manager) startCompact(s *Session, why string) {
	s.update(func(i *Info) { i.CompactNext = false })
	s.mu.Lock()
	s.compacting = true
	s.compacted, s.compactLeft = true, 0
	s.mu.Unlock()
	s.forgetRequestsTold()
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Compacting the context: " + why})
	go m.deliver(s, "/"+firstNonEmpty(m.compactCommand(s), "compact"))
}

// compactBeforePrompt starts a due compaction instead of delivering a message; the message
// waits in the queue for it.
func (m *Manager) compactBeforePrompt(s *Session, q queuedMsg) bool {
	if _, _, slash := slashCommand(q.text); slash {
		return false
	}
	why := m.compactDue(s)
	if why == "" {
		return false
	}
	s.forgetRequestsTold() // the compacted context may have lost them
	q.note = m.requestNote(s, q.text)
	s.modify(q.item, func(it *Item) { it.Queued = true })
	s.mu.Lock()
	s.queue = append(s.queue, q)
	n := len(s.queue)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
	m.startCompact(s, why)
	return true
}
