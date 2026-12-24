// Changing a running chat's agent sign-in or its work plan: another sign-in of the same agent resumes the chat's own session in place, another agent takes over in a new chat of the same group (as failover does), and an edited plan lets loop mode continue on the next sign-in when this one stops.
package agentchat

import (
	"fmt"
	"slices"
	"strings"
)

// validatePlan checks a plan's agents: known, each at most once, and not too many.
func (m *Manager) validatePlan(pl *Plan) error {
	if len(pl.Targets) == 0 && pl.Fallback == nil {
		return fmt.Errorf("%w: a plan needs at least one agent", ErrBadRequest)
	}
	if len(pl.Targets) > 12 {
		return fmt.Errorf("%w: a plan has at most 12 metered agents", ErrBadRequest)
	}
	all := append([]Target(nil), pl.Targets...)
	if pl.Fallback != nil {
		all = append(all, *pl.Fallback)
	}
	for i, t := range all {
		if _, err := m.provider(t.Provider); err != nil {
			return fmt.Errorf("%w: unknown agent %q in the plan", ErrBadRequest, t.Provider)
		}
		for _, u := range all[:i] {
			if sameTarget(t, u) {
				// The fallback's limits are never checked, so it cannot also be a metered agent.
				return fmt.Errorf("%w: %s%s is in the plan twice", ErrBadRequest, t.Provider, accountSuffix(t.Account))
			}
		}
	}
	return nil
}

// setPlan replaces a chat's plan (nil or empty clears it). A plan always moves work on at a
// limit, so it turns failover on; clearing it leaves failover as it was.
func (m *Manager) setPlan(s *Session, pl *Plan) error {
	if pl != nil && len(pl.Targets) == 0 && pl.Fallback == nil {
		pl = nil
	}
	if pl != nil {
		if err := m.validatePlan(pl); err != nil {
			return err
		}
		c := &Plan{Targets: slices.Clone(pl.Targets)}
		if pl.Fallback != nil {
			f := *pl.Fallback
			c.Fallback = &f
		}
		pl = c
	}
	s.update(func(i *Info) {
		i.Plan = pl
		if pl != nil {
			i.Failover = true
		}
	})
	return nil
}

// sharesSessions reports whether a chat on account a of provider can resume its session on
// account b: Covey's Claude Code and Codex sign-ins keep only credentials apart and share the
// device's transcripts, and so does the default sign-in. Separate login folders do not.
func (m *Manager) sharesSessions(provider, a, b string) bool {
	if !slices.Contains(signinAgents, loginFamily(provider)) {
		return false
	}
	for _, acct := range []string{a, b} {
		if acct != "" && !m.isCoveySignin(provider, acct) {
			return false
		}
	}
	return true
}

// switchTarget moves a chat to target t now. Another sign-in of the same agent that shares its
// transcripts takes over in place: the agent stops and the next message resumes the same
// session under the new sign-in, so the chat keeps its history. Anything else continues in a
// new chat of the same group, linked from this one, with the takeover message failover sends.
// It returns the chat that now holds the work.
func (m *Manager) switchTarget(s *Session, t Target) (Info, error) {
	cur := s.Info()
	if cur.Next != "" {
		return Info{}, fmt.Errorf("%w: this chat's work already moved to another chat", ErrBadRequest)
	}
	p, err := m.provider(t.Provider)
	if err != nil {
		return Info{}, fmt.Errorf("%w: unknown agent %q", ErrBadRequest, t.Provider)
	}
	if t.Account != "" && m.login(p.ID, t.Account) == nil && m.borrowed(p.ID, t.Account) == nil && !m.isCoveySignin(p.ID, t.Account) {
		return Info{}, fmt.Errorf("%w: %s has no sign-in %q on this device", ErrBadRequest, p.Name, t.Account)
	}
	if len(p.Command) == 0 || m.Launcher.lookPath(p.Command[0]) == "" {
		return Info{}, fmt.Errorf("%w: %s is not installed", ErrBadRequest, p.Name)
	}
	if to := m.lentTo(p.ID, t.Account); t.Account != "" && to != "" {
		return Info{}, fmt.Errorf("%w: %s%s is lent to %s", ErrBadRequest, p.Name, accountSuffix(t.Account), to)
	}
	if !s.startMove() {
		return Info{}, fmt.Errorf("%w: the chat is already moving", ErrBadRequest)
	}
	defer s.endMove()
	if t.Provider == cur.Provider && t.Account == cur.Account && t.Model == "" && t.Effort == "" {
		return cur, nil
	}
	label := p.Name + accountSuffix(t.Account)
	if t.Provider == cur.Provider && (t.Account == cur.Account || m.sharesSessions(p.ID, cur.Account, t.Account)) {
		s.stopDriver()
		m.endChatUnlock(s)
		s.update(func(i *Info) {
			if i.Account != t.Account || (t.Model != "" && t.Model != i.Model) {
				i.ResolvedModel, i.ModelSwitch = "", nil
			}
			if t.Model != "" {
				i.chosenModel()
			}
			i.Account = t.Account
			if t.Model != "" {
				i.Model = t.Model
			}
			if t.Effort != "" {
				i.Effort = t.Effort
			}
			i.Limits = nil // the new sign-in's windows arrive with its first reply
			i.AccountLimits = m.cachedLimits(i.Provider, i.Account)
			i.QuotaWait, i.QuotaWhy = 0, ""
			if i.Status == StatusError {
				i.Status, i.Error = StatusSleeping, ""
			}
		})
		notice := "Switched to " + label + ". The next message continues this session there."
		if t.Continue {
			notice = "Switched to " + label + " and continuing this session there."
		}
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: notice})
		info := s.Info()
		if info.Loop {
			go m.loopContinue(s)
		} else if t.Continue {
			go func() { _ = m.Prompt(info.ID, "continue") }()
		}
		return info, nil
	}
	why := "the owner switched it to " + label
	prompt := "continue\n\n(Covey handoff: the previous agent, " + cur.ProviderName + accountSuffix(cur.Account) +
		", was stopped because " + why + ". Its work is in this folder; take over from the project's lock file, PROGRESS.md or handoff and continue.)"
	note := "Switched to " + label + ". The work continues in a new chat of this group."
	next, err := m.moveTo(s, p, t, prompt, note)
	if err != nil {
		return Info{}, err
	}
	return next, nil
}

// planMoveTarget is where a chat goes when its plan was saved without the sign-in it runs on
// (the owner unticked it): the plan's first sign-in that can take work now, else its fallback.
// The work continues there at once when the chat was working, waiting for quota or stopped on
// an error; an idle chat moves and waits for the next message (or loop mode).
func (m *Manager) planMoveTarget(s *Session) (Target, bool) {
	cur := s.Info()
	if cur.Plan == nil || cur.Next != "" {
		return Target{}, false
	}
	here := Target{Provider: cur.Provider, Account: cur.Account}
	if isFallback(cur.Plan, here) || slices.ContainsFunc(cur.Plan.Targets, func(t Target) bool { return sameTarget(t, here) }) {
		return Target{}, false
	}
	m.refreshQuotas(cur.Plan.Targets)
	cont := cur.busy() || cur.Status == StatusStarting || cur.QuotaWait > 0 || cur.Status == StatusError
	for _, t := range cur.Plan.Targets {
		if _, busy := m.targetFree(cur.Plan, t); busy == "" {
			t.Continue = cont
			return t, true
		}
	}
	if f := cur.Plan.Fallback; f != nil {
		t := *f
		t.Continue = cont
		return t, true
	}
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "None of the ticked sign-ins can take work now, so this chat stays on " +
		cur.ProviderName + accountSuffix(cur.Account) + ". Switch it by hand, or wait until one has quota again."})
	return Target{}, false
}

// planSummary names a plan's sign-ins in order, for notices.
func planSummary(pl *Plan) string {
	if pl == nil {
		return ""
	}
	var parts []string
	for _, t := range pl.Targets {
		parts = append(parts, t.Provider+accountSuffix(t.Account))
	}
	if pl.Fallback != nil {
		parts = append(parts, "fallback "+pl.Fallback.Provider+accountSuffix(pl.Fallback.Account))
	}
	return strings.Join(parts, " → ")
}
