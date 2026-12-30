// Automatic retry of turns that end on a temporary service error (overloaded, 5xx, a dropped connection).
package agentchat

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"time"
)

// retryDelays are the waits before each automatic "continue" after a temporary service error.
// A turn that ends without an error starts the count again.
var retryDelays = []time.Duration{20 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute}

var transientRE = regexp.MustCompile(`(?i)(\b(424|500|502|503|504|520|522|524|529)\b|overloaded|(model |stream )?connection (was )?interrupted|retry the (turn|request)|at capacity|internal server error|server[_ ]error|service unavailable|bad gateway|gateway time-?out|temporarily unavailable|try again (in a moment|later|shortly)|high demand|stream (disconnected|error|closed)|connection (error|reset|refused|closed|lost)|econnreset|etimedout|econnrefused|socket hang up|network error|fetch failed|request timed out|timed out waiting)`)

// isTransientError reports an error that usually clears by itself, so the turn is worth retrying.
// Usage limits are not transient: they go to failover.
func isTransientError(text string) bool {
	return text != "" && !isLimitError(text) && transientRE.MatchString(text)
}

// retryLimit is how many automatic retries a chat allows.
func retryLimit(info Info) int {
	if info.RetryLimit != nil {
		return *info.RetryLimit
	}
	return len(retryDelays)
}

// retryTurn schedules a "continue" after a temporary service error. It reports false when the
// retries are used up (the caller then fails over or tells the owner).
func (m *Manager) retryTurn(s *Session, errText string) bool {
	limit := retryLimit(s.Info())
	s.mu.Lock()
	n := s.retries
	if n >= limit {
		s.retries = 0
		s.mu.Unlock()
		return false
	}
	s.retries++
	gen, rgen := s.promptGen, s.retryGen
	s.mu.Unlock()
	wait := retryDelays[min(n, len(retryDelays)-1)]
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: fmt.Sprintf(
		"The agent's service failed for now (%s). Covey sends \"continue\" in %s (try %d of %d); a message from you or Stop retrying cancels this.",
		clipN(firstLine(errText), 160), wait.Round(time.Second), n+1, limit)})
	s.update(func(i *Info) {
		i.Activity, i.Retrying, i.RetryAt = "Retrying after a service error", n+1, time.Now().Add(wait).UnixMilli()
	})
	go func() {
		time.Sleep(wait)
		m.sendRetry(s, gen, rgen)
	}()
	return true
}

// sendRetry sends a scheduled retry's "continue" unless the owner wrote or stopped meanwhile.
// A chat whose agent exited after the error (sleeping, or error when it died) is resumed by
// the message; only a chat that is working or waiting already went on by itself. A retry that
// cannot be sent counts as a failed try, so the owner always hears when Covey gives up.
func (m *Manager) sendRetry(s *Session, gen, rgen int) {
	info := s.Info()
	s.mu.Lock()
	stale := s.promptGen != gen || s.retryGen != rgen
	s.mu.Unlock()
	if stale || m.stopping.Load() {
		return // a stopping agent leaves it saved for the next one (resumeRetries)
	}
	s.update(func(i *Info) { i.Retrying, i.RetryAt = 0, 0 })
	if _, err := m.Get(info.ID); err != nil || info.Next != "" || info.busy() || info.Status == StatusStarting {
		return
	}
	if err := m.Prompt(info.ID, "continue"); err != nil {
		why := "Covey could not send \"continue\": " + err.Error()
		if !m.retryTurn(s, why) {
			m.serviceFailed(s, why)
		}
	}
}

// resumeRetries sends the retries that were waiting when Covey's agent stopped (an update or a
// restart): their timers died with it. Each goes out when it was due, or shortly after start.
func (m *Manager) resumeRetries(ctx context.Context, ids []string) {
	m.mu.Lock()
	list := make([]*Session, 0, len(ids))
	for _, id := range ids {
		if s := m.sessions[id]; s != nil {
			list = append(list, s)
		}
	}
	m.mu.Unlock()
	for _, s := range list {
		s.mu.Lock()
		gen, rgen := s.promptGen, s.retryGen
		if s.retries == 0 {
			s.retries = max(s.info.Retrying, 1) // the count goes on from the saved try
		}
		s.mu.Unlock()
		wait := max(time.Until(time.UnixMilli(s.Info().RetryAt)), cmp.Or(m.loopResumeDelay, loopResumeDelay))
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
				m.sendRetry(s, gen, rgen)
			}
		}()
	}
}

// StopRetry calls off a pending automatic retry; a loop stops too, without calling the owner
// (they are here).
func (m *Manager) StopRetry(id string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	s.mu.Lock()
	pending := s.retries > 0
	s.retryGen++
	s.retries = 0
	s.mu.Unlock()
	if !pending && s.Info().Retrying == 0 {
		return s.Info(), nil
	}
	s.update(func(i *Info) { i.Retrying, i.RetryAt, i.Activity = 0, 0, "" })
	if s.Info().Loop {
		m.pauseLoop(s, "You stopped the retries.", "")
	} else {
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "You stopped the retries. Send a message to try again."})
	}
	return s.Info(), nil
}

// RetryNow sends the pending automatic retry ("continue") at once, or ends the request the
// agent itself keeps retrying within the turn and sends it again.
func (m *Manager) RetryNow(id string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	if i := s.Info(); i.Retrying == 0 && i.AgentRetry > 0 && i.busy() {
		return i, m.resendRequest(s)
	}
	if s.Info().Retrying == 0 {
		return s.Info(), fmt.Errorf("%w: no retry is waiting", ErrBadRequest)
	}
	s.mu.Lock()
	s.retryGen++ // the timer's retry is this one
	s.mu.Unlock()
	s.update(func(i *Info) { i.Retrying, i.RetryAt = 0, 0 })
	if err := m.Prompt(id, "continue"); err != nil {
		return s.Info(), err
	}
	return s.Info(), nil
}

// retriesDone ends a run of retries after a turn that went through.
func (s *Session) retriesDone() {
	s.mu.Lock()
	s.retries = 0
	s.mu.Unlock()
	if s.Info().Retrying != 0 {
		s.update(func(i *Info) { i.Retrying, i.RetryAt = 0, 0 })
	}
}

// willRetry reports whether a turn that ended with errText will be retried automatically.
func (s *Session) willRetry(errText string) bool {
	if !isTransientError(errText) {
		return false
	}
	limit := retryLimit(s.Info())
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.cancelled && s.retries < limit
}

// serviceFailed handles a service error that outlasted the retries: failover when the chat
// allows it, otherwise the owner is told (and loop mode stops).
func (m *Manager) serviceFailed(s *Session, errText string) {
	info := s.Info()
	why := clipN(firstLine(errText), 200)
	if info.Failover {
		if next, err := m.failover(s, why, failService); err == nil {
			m.notify(Notice{Kind: NoticeFailover, Title: info.ProviderName + " kept failing",
				Body: "Continuing with " + next.ProviderName + accountSuffix(next.Account) + ": " + info.Title, Chat: &next})
			return
		}
	}
	msg := fmt.Sprintf("The service still failed after %d tries: %s", retryLimit(info), why)
	if retryLimit(info) == 0 {
		msg = "The service failed and automatic retries are off: " + why
	}
	if info.Loop {
		m.pauseLoop(s, msg, retryAlert(info))
		return
	}
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: msg + ". Send a message to try again."})
	m.notify(Notice{Kind: NoticeLoop, Title: info.ProviderName + ": " + info.Title, Body: msg, Chat: &info,
		Urgent: retryAlert(info) == LoopAlertRing})
}
