// Loop chats and usage limits: a looping chat whose agents are all at their limits waits and re-checks every two minutes, and one on its plan's fallback moves back to a metered agent as soon as one has quota.
package agentchat

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// quotaPoll is how often a looping chat that waits for quota, or runs on its plan's unmetered
// fallback, re-reads its agents' 5-hour and weekly limits.
var quotaPoll = 2 * time.Minute

// quotaNext is when the watcher's next check runs (Unix ms; 0 before it starts).
var quotaNext atomic.Int64

// pollText says how often the watcher checks, in words ("2 minutes").
func pollText() string {
	if quotaPoll%time.Minute == 0 {
		if n := int(quotaPoll / time.Minute); n != 1 {
			return strconv.Itoa(n) + " minutes"
		}
		return "minute"
	}
	return quotaPoll.String()
}

func nextQuotaCheck() int64 {
	if n := quotaNext.Load(); n > time.Now().UnixMilli() {
		return n
	}
	return time.Now().Add(quotaPoll).UnixMilli()
}

// runQuotaWatch checks waiting and fallback loop chats every quotaPoll until ctx ends.
func (m *Manager) runQuotaWatch(ctx context.Context) {
	for {
		quotaNext.Store(time.Now().Add(quotaPoll).UnixMilli())
		select {
		case <-ctx.Done():
			return
		case <-time.After(quotaPoll):
		}
		m.quotaTick()
	}
}

// quotaTick runs one check of every chat waiting for quota or running on a plan fallback.
func (m *Manager) quotaTick() {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		info := s.Info()
		if info.Next != "" {
			if info.QuotaWait != 0 {
				s.update(func(i *Info) { i.QuotaWait, i.QuotaWhy = 0, "" })
			}
			continue
		}
		switch {
		case info.QuotaWait != 0:
			if waitsForQuota(info) {
				m.quotaRecheck(s)
			} else {
				s.update(func(i *Info) { i.QuotaWait, i.QuotaWhy = 0, "" })
			}
		case info.Plan != nil && isFallback(info.Plan, Target{Provider: info.Provider, Account: info.Account}) && (info.Loop || info.busy()):
			m.fallbackRecheck(s)
		}
	}
}

// waitsForQuota reports whether a chat stopped by a usage limit continues by itself later.
func waitsForQuota(info Info) bool { return info.Loop || info.WaitQuota || hasAutoSwitch(info) }

// stoppedAtLimit is the usage-limit error an idle chat's work ended on, or "".
func (s *Session) stoppedAtLimit() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.info.busy() || s.info.Status == StatusStarting || s.info.QuotaWait != 0 || s.info.Next != "" {
		return ""
	}
	for k := len(s.items) - 1; k >= 0; k-- {
		switch it := s.items[k]; it.Kind {
		case KindNotice:
		case KindError:
			if _, full := limitFull(s.info.Limits); full || isLimitError(it.Text) {
				return it.Text
			}
			return ""
		default:
			return ""
		}
	}
	return ""
}

// waitForQuota pauses a chat when every agent it may use is at its limit: the chat waits
// (whether Loop mode is on or off when sign-in auto-switching is enabled), and the watcher
// continues it on the first agent whose 5-hour and weekly windows both have room again.
func (m *Manager) waitForQuota(s *Session, why string) {
	first := s.Info().QuotaWait == 0
	s.update(func(i *Info) {
		i.QuotaWait, i.QuotaWhy, i.LoopNote, i.Activity = nextQuotaCheck(), clipN(why, 300), "", ""
	})
	if !first {
		return
	}
	info := s.Info()
	text := "Usage limit reached (" + clipN(why, 200) + "). Covey checks the 5-hour and weekly limits every " +
		pollText() + " and continues on the first sign-in with room in both."
	if !info.Loop && !hasAutoSwitch(info) {
		text = "Usage limit reached (" + clipN(why, 200) + "). Covey checks the 5-hour and weekly limits every " +
			pollText() + " and continues here once both have room."
	}
	if info.Loop {
		text = "Usage limit reached (" + clipN(why, 200) + "). The loop waits: Covey checks the 5-hour and weekly limits every " +
			pollText() + " and continues on the first agent with room in both."
	}
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: text})
	m.notify(Notice{Kind: NoticeLoop, Title: "Waiting for quota · " + info.ProviderName + ": " + info.Title, Body: clipN(why, 200), Chat: &info})
}

// QuotaCheck runs a waiting chat's quota check now (the owner tapped Check now).
func (m *Manager) QuotaCheck(id string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	if s.Info().QuotaWait == 0 {
		return s.Info(), nil
	}
	m.quotaRecheckAge(s, 0)
	return s.Info(), nil
}

// startMove claims the chat for a move (planReturn, a fallback return or a quota resume) so
// two of them never run at once.
func (s *Session) startMove() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.moving {
		return false
	}
	s.moving = true
	return true
}

func (s *Session) endMove() {
	s.mu.Lock()
	s.moving = false
	s.mu.Unlock()
}

// quotaCandidates are the targets a waiting chat may continue on, best first: with failover,
// the plan or failover order (this agent first when there is no plan); without, only itself.
func (m *Manager) quotaCandidates(info Info) []Target {
	here := Target{Provider: info.Provider, Account: info.Account, Model: info.Model, Effort: info.Effort}
	if !hasAutoSwitch(info) {
		return []Target{here}
	}
	order := m.failoverOrder(info)
	if info.Plan != nil {
		for _, t := range order {
			if sameTarget(t, here) {
				return order
			}
		}
		return append(order, here)
	}
	out := []Target{here}
	for _, t := range order {
		if !sameTarget(t, here) {
			out = append(out, t)
		}
	}
	return out
}

func (m *Manager) quotaRecheck(s *Session) { m.quotaRecheckAge(s, quotaPoll*3/4) }

// quotaRecheckAge re-reads limits older than age and continues the waiting chat on the first
// candidate with room: in place when that is its own agent, else in a new chat.
func (m *Manager) quotaRecheckAge(s *Session, age time.Duration) {
	info := s.Info()
	if info.busy() || info.Status == StatusStarting || !s.startMove() {
		return // the owner's message is running; its end decides
	}
	defer s.endMove()
	cands := m.quotaCandidates(info)
	var metered []Target
	for _, t := range cands {
		if !isFallback(info.Plan, t) {
			metered = append(metered, t)
		}
	}
	m.refreshQuotasWithin(metered, age)
	here := Target{Provider: info.Provider, Account: info.Account}
	var reasons []string
	for _, t := range cands {
		p, busy := m.targetFree(info.Plan, t)
		if busy != "" {
			reasons = append(reasons, busy)
			continue
		}
		name := p.Name + accountSuffix(t.Account)
		if sameTarget(t, here) {
			fresh := m.quotaLimits(t)
			s.update(func(i *Info) {
				i.QuotaWait, i.QuotaWhy = 0, ""
				i.Limits = openLimits(i.Limits, fresh)
			})
			goes := "The work continues"
			if info.Loop {
				goes = "The loop continues"
			}
			s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: name + " has quota again. " + goes + "."})
			m.notify(Notice{Kind: NoticeLoop, Title: name + " has quota again", Body: goes + ": " + info.Title, Chat: &info})
			go func() { _ = m.Prompt(info.ID, firstNonEmpty(info.LoopPrompt, "continue")) }()
			return
		}
		prompt := firstNonEmpty(info.LoopPrompt, "continue") + "\n\n(Covey: every agent of this chat stopped at its usage limit and the loop waited; " +
			name + " has quota again, so the work continues here. The previous agent was " + info.ProviderName + accountSuffix(info.Account) +
			". Its work is in this folder; take over from the project's lock file, PROGRESS.md or handoff and continue.)"
		next, err := m.moveTo(s, p, t, prompt, name+" has quota again. The loop continues with it in a new chat.")
		if err != nil {
			reasons = append(reasons, p.Name+": "+err.Error())
			continue
		}
		s.update(func(i *Info) { i.QuotaWait, i.QuotaWhy = 0, "" })
		m.notify(Notice{Kind: NoticeFailover, Title: name + " has quota again",
			Body: "The loop continues from " + info.ProviderName + ": " + info.Title, Chat: &next})
		return
	}
	why := strings.Join(reasons, "; ")
	s.update(func(i *Info) { i.QuotaWait, i.QuotaWhy = nextQuotaCheck(), clipN(firstNonEmpty(why, i.QuotaWhy), 300) })
}

// fallbackRecheck moves a looping chat on its plan's fallback back to the first metered agent
// with quota, stopping a turn the fallback is in the middle of.
func (m *Manager) fallbackRecheck(s *Session) {
	info := s.Info()
	if info.Status == StatusStarting || !s.startMove() {
		return
	}
	defer s.endMove()
	m.backToPlan(s, firstNonEmpty(info.LoopPrompt, "continue"), quotaPoll*3/4)
}

// backToPlan moves a chat on its plan's fallback to the first plan target with quota, with
// text as the new chat's first message. The caller holds the move claim.
func (m *Manager) backToPlan(s *Session, text string, age time.Duration) bool {
	cur := s.Info()
	m.refreshQuotasWithin(cur.Plan.Targets, age)
	midTurn := cur.busy()
	for _, t := range cur.Plan.Targets {
		p, busy := m.targetFree(cur.Plan, t)
		if busy != "" {
			continue
		}
		stopped := ""
		if midTurn {
			stopped = " (stopped in the middle of its turn)"
		}
		prompt := text + "\n\n(Covey plan: " + p.Name + accountSuffix(t.Account) + " has quota again, so the work moves back to it from the fallback, " +
			cur.ProviderName + accountSuffix(cur.Account) + stopped + ". The work is in this folder; take over from the project's lock file, PROGRESS.md or handoff and continue.)"
		next, err := m.moveTo(s, p, t, prompt, p.Name+accountSuffix(t.Account)+" has quota again. The work moves back to it in a new chat.")
		if err != nil {
			continue
		}
		m.notify(Notice{Kind: NoticeFailover, Title: p.Name + accountSuffix(t.Account) + " has quota again",
			Body: "Moving back from " + cur.ProviderName + ": " + cur.Title, Chat: &next})
		return true
	}
	return false
}

// quotaLimits is target t's last limits readout.
func (m *Manager) quotaLimits(t Target) []Limit {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	q, ok := m.quotas[accountKey(t.Provider, t.Account)]
	if !ok && t.Account == "" {
		q = m.quotas[t.Provider]
	}
	return q.Limits
}

// openLimits replaces a chat's own limits with a fresh readout that has room, or drops the
// full windows the readout no longer backs, so the loop does not stop again on old figures.
func openLimits(own, fresh []Limit) []Limit {
	if len(fresh) > 0 {
		return append([]Limit(nil), fresh...)
	}
	var out []Limit
	for _, l := range own {
		if _, full := limitFull([]Limit{l}); !full {
			out = append(out, l)
		}
	}
	return out
}
