// Background work that outlives a turn: names the agent's background tasks, keeps its process alive while they run, and records, announces and hands back work lost when the process ends anyway.
package agentchat

import (
	"fmt"
	"strings"
	"time"
)

// BackgroundTask is one of the agent's background shells or subagents.
type BackgroundTask struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Since int64  `json:"since"`          // Unix ms
	Kind  string `json:"kind,omitempty"` // TaskHelper or TaskShell (empty: not known)
}

// Kinds of background tasks.
const (
	TaskHelper = "helper" // a subagent or workflow
	TaskShell  = "shell"
)

// LostWork records background tasks that stopped because the agent's process ended.
type LostWork struct {
	At     int64    `json:"at"` // Unix ms
	Reason string   `json:"reason"`
	Count  int      `json:"count"`
	Tasks  []string `json:"tasks,omitempty"`
	// Alerted: the owner was told (an agent restart records it and alerts after starting).
	Alerted bool `json:"alerted,omitempty"`
	// ByOwner: the owner chose Stop everything, so asking to go on is what brings the work back.
	ByOwner bool `json:"by_owner,omitempty"`
}

// exitReasoner is a driver that can say how its process ended.
type exitReasoner interface{ exitReason() string }

// backgroundDoneWait is how long the end of the last background task waits for the agent to
// start a turn by itself (Claude Code does when it waited for the work) before Covey alerts.
var backgroundDoneWait = 30 * time.Second

// setBackground records the running background tasks. When the last one ends while no turn
// runs and the agent does not go on by itself, the owner hears that the work is finished.
func (s *Session) setBackground(tasks []BackgroundTask) {
	before := s.Info().Background
	s.update(func(i *Info) {
		i.Background, i.BackgroundTasks = len(tasks), tasks
		if len(tasks) == 0 {
			i.BackgroundTasks = nil
		}
	})
	if before == 0 || len(tasks) > 0 || s.m == nil {
		return
	}
	s.mu.Lock()
	s.bgGen++
	gen := s.bgGen
	s.mu.Unlock()
	go func() {
		time.Sleep(backgroundDoneWait)
		s.mu.Lock()
		same := s.bgGen == gen
		s.mu.Unlock()
		info := s.Info()
		if !same || info.Status != StatusIdle || info.Background > 0 || s.m.OnAttention == nil {
			return
		}
		s.m.attention(s, Attention{Info: info, Title: info.Title, Body: "Background work finished"})
	}()
}

// noteLostWork records that the agent's process ended (why) while background tasks ran. It
// reports whether there was such work; the caller alerts the owner (alertLost).
func (s *Session) noteLostWork(why string) bool {
	info := s.Info()
	if info.Background <= 0 {
		return false
	}
	names := make([]string, 0, len(info.BackgroundTasks))
	for _, t := range info.BackgroundTasks {
		names = append(names, t.Name)
	}
	lw := &LostWork{At: time.Now().UnixMilli(), Reason: firstNonEmpty(why, "the agent stopped"), Count: info.Background, Tasks: names}
	s.update(func(i *Info) {
		i.LostWork, i.Background, i.BackgroundTasks = lw, 0, nil
	})
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: lw.notice()})
	return true
}

func (lw *LostWork) what() string {
	what := fmt.Sprintf("%d background task", lw.Count)
	if lw.Count != 1 {
		what += "s"
	}
	if len(lw.Tasks) > 0 {
		what += " (" + strings.Join(lw.Tasks, ", ") + ")"
	}
	return what
}

func (lw *LostWork) notice() string {
	what, it := "The "+lw.what()[2:], "it"
	if lw.Count != 1 {
		what, it = lw.what(), "them"
	}
	if lw.ByOwner {
		return fmt.Sprintf("You stopped the reply and %s. Send \"continue\" to go on with %s too.", lw.what(), it)
	}
	return fmt.Sprintf("%s stopped at %s: %s. Your next message asks the agent to resume %s.",
		what, time.UnixMilli(lw.At).UTC().Format("15:04Z"), lw.Reason, it)
}

// prompt is the note Covey puts before the owner's next message, so the agent resumes the work.
func (lw *LostWork) prompt() string {
	if lw.ByOwner {
		return fmt.Sprintf("[Covey: at %s the owner stopped your turn and %s. Leave that work stopped unless the message below "+
			"asks to continue or resume; Covey told the owner that this also means these helpers, so it is then their explicit "+
			"request to resume them from their saved transcripts or start them again.]",
			time.UnixMilli(lw.At).UTC().Format(time.RFC3339), lw.what())
	}
	return fmt.Sprintf("[Covey: your previous process ended at %s (%s) while %s still ran; that work stopped "+
		"and its results never arrived. Check what it left behind and resume it if it is still needed.]",
		time.UnixMilli(lw.At).UTC().Format(time.RFC3339), lw.Reason, lw.what())
}

// alertLost tells the owner once about background work that stopped.
func (m *Manager) alertLost(s *Session) {
	info := s.Info()
	if info.LostWork == nil || info.LostWork.Alerted {
		return
	}
	s.update(func(i *Info) {
		if i.LostWork != nil {
			i.LostWork.Alerted = true
		}
	})
	if m.OnAttention != nil {
		m.attention(s, Attention{Info: info, Title: info.Title, Body: info.LostWork.notice(), Failed: true})
	}
}

// alertLostAll alerts the work lost when the previous Covey agent stopped (at start).
func (m *Manager) alertLostAll() {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		m.alertLost(s)
	}
}

// takeLostWork returns the note for the agent about lost work, once, and clears it.
func (s *Session) takeLostWork() string {
	info := s.Info()
	if info.LostWork == nil {
		return ""
	}
	note := info.LostWork.prompt()
	s.update(func(i *Info) { i.LostWork = nil })
	return note
}
