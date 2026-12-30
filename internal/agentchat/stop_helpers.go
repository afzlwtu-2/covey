// Stopping a turn without losing its helpers: Stop ends only the main reply, a helper or background shell stops on its own, Stop everything ends both, and Retry now sends a stuck request again.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// taskStopper is a driver that can stop one background task while the others go on.
type taskStopper interface {
	stopTask(ctx context.Context, id string) error
}

// helperKind says what a Claude background task is: a helper (subagent or workflow) or a shell.
func helperKind(taskType string) string {
	switch {
	case taskType == "":
		return ""
	case strings.Contains(taskType, "bash") || strings.Contains(taskType, "shell"):
		return TaskShell
	}
	return TaskHelper
}

// StopTask stops one background task of chat id; the turn and the other tasks go on.
func (m *Manager) StopTask(id, task string) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	if !slices.ContainsFunc(s.Info().BackgroundTasks, func(t BackgroundTask) bool { return t.ID == task }) {
		return s.Info(), fmt.Errorf("%w: that background task has already ended", ErrBadRequest)
	}
	d, ok := s.driver().(taskStopper)
	if !ok {
		return s.Info(), fmt.Errorf("%w: this agent cannot stop one background task; use Stop", ErrBadRequest)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.Info(), d.stopTask(ctx, task)
}

// StopAll stops the running turn, every background task and every background chat. The owner's next message tells the
// agent which helpers it ended, so asking to go on also covers them.
func (m *Manager) StopAll(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	tasks := s.Info().BackgroundTasks
	d, _ := s.driver().(taskStopper)
	if s.Info().busy() {
		err = m.Cancel(id)
	}
	var names []string
	for _, c := range m.children(id) {
		if ci := c.Info(); ChildState(ci) == childWorking || ChildState(ci) == childWaiting {
			if _, cerr := m.StopChild(id, ci.ID); cerr != nil {
				err = errors.Join(err, cerr)
				continue
			}
			names = append(names, "background chat "+ci.Title)
		}
	}
	if d == nil {
		tasks = nil
	}
	// A helper is woken by the end of a task it started, so helpers stop before shells.
	slices.SortStableFunc(tasks, func(a, b BackgroundTask) int {
		return strings.Compare(a.Kind, b.Kind) // "helper" before "shell"
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, t := range tasks {
		if terr := d.stopTask(ctx, t.ID); terr != nil {
			// Stopping its helper ended this one already, or the agent does not answer.
			if ctx.Err() != nil {
				err = errors.Join(err, terr)
				break
			}
			continue
		}
		names = append(names, t.Name)
	}
	if len(names) == 0 {
		return err
	}
	lw := &LostWork{At: nowMS(), Reason: "you stopped everything", Count: len(names), Tasks: names, Alerted: true, ByOwner: true}
	s.update(func(i *Info) { i.LostWork = lw })
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: lw.notice()})
	return err
}

// resendRequest ends the request the agent is stuck on and asks it to go on at once. Its
// background tasks keep running.
func (m *Manager) resendRequest(s *Session) error {
	d := s.driver()
	if d == nil {
		return fmt.Errorf("%w: the agent is not running", ErrBadRequest)
	}
	s.mu.Lock()
	s.resend = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.interrupt(ctx); err != nil {
		s.takeResend()
		return err
	}
	return nil
}

// takeResend reports, once, that the turn ending now was stopped only to send its request again.
func (s *Session) takeResend() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.resend
	s.resend = false
	return was
}

// goOn continues a turn that resendRequest ended: with the owner's queued message, else "continue".
func (m *Manager) goOn(s *Session) {
	if m.sendQueued(s) {
		return
	}
	if err := m.prompt(s, "continue", nil, false, false); err != nil {
		s.upsert(Item{ID: "err-" + newID(), Kind: KindError, Text: "Could not send the request again: " + err.Error()})
	}
}
