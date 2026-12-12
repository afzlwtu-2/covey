// Context compaction Covey starts itself: before the owner's next message when asked (CompactNext), or when a turn ends with the context past the chat's limit (CompactAt, e.g. 97% used is the CLI's "3% left until auto-compact"), with the agent's own /compact.
package agentchat

import (
	"fmt"
	"slices"
)

// canCompact reports whether the chat's agent compacts its context on /compact.
func (m *Manager) canCompact(s *Session) bool {
	info := s.Info()
	if p, err := m.provider(info.Provider); err == nil && (p.Protocol == ProtoClaude || p.Protocol == ProtoCodex) {
		return true
	}
	return slices.ContainsFunc(info.Commands, func(c Command) bool { return c.Name == "compact" })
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
	if !info.CompactNext && info.CompactAt <= 0 {
		return ""
	}
	if !m.canCompact(s) {
		return ""
	}
	if info.CompactNext {
		return "as you asked, before your next message"
	}
	if pct := contextPercent(info); pct >= float64(info.CompactAt) {
		return fmt.Sprintf("%.0f%% of the context is used (the limit is %d%%)", pct, info.CompactAt)
	}
	return ""
}

// startCompact runs /compact as its own turn; queued messages follow when it ends.
func (m *Manager) startCompact(s *Session, why string) {
	s.update(func(i *Info) { i.CompactNext = false })
	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Compacting the context: " + why})
	go m.deliver(s, "/compact")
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
	s.modify(q.item, func(it *Item) { it.Queued = true })
	s.mu.Lock()
	s.queue = append(s.queue, q)
	n := len(s.queue)
	s.mu.Unlock()
	s.update(func(i *Info) { i.Queued = n })
	m.startCompact(s, why)
	return true
}
