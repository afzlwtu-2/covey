// Project chat settings persist alert subscriptions and interaction and permission modes by host folder.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"covey/internal/cpushare"
)

type projectChatPolicy struct {
	Alerts      *[]string         `json:"alerts,omitempty"`
	Interaction *string           `json:"interaction,omitempty"`
	Modes       map[string]string `json:"modes,omitempty"`
}

type projectChatPolicies struct {
	mu    sync.Mutex
	byDir map[string]projectChatPolicy
	err   error
}

func projectChatDir(i Info) string {
	// A background chat keeps what its parent chat gave it, not the folder's settings.
	if i.Quick || i.Cwd == "" || i.Parent != "" {
		return ""
	}
	dir := filepath.Clean(i.Cwd)
	if filepath.IsAbs(dir) {
		// Android calls the same app directory by both paths.
		const data = "/data/user/0/com.termux"
		if dir == data || strings.HasPrefix(dir, data+"/") {
			dir = "/data/data/com.termux" + dir[len(data):]
		}
		return dir
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

func (m *Manager) projectChatPolicyFile() string {
	return filepath.Join(m.State, "agentchat", "project-chat-settings.json")
}

func (m *Manager) projectPermissionModes() map[string]map[string]string {
	m.projectChat.mu.Lock()
	defer m.projectChat.mu.Unlock()
	out := make(map[string]map[string]string)
	for dir, policy := range m.projectChat.byDir {
		if len(policy.Modes) != 0 {
			// The inner map is replaced, never modified, when an owner edits it.
			out[dir] = policy.Modes
		}
	}
	return out
}

func (m *Manager) loadProjectChatPolicies() {
	m.projectChat.byDir = make(map[string]projectChatPolicy)
	data, err := os.ReadFile(m.projectChatPolicyFile())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(data, &m.projectChat.byDir)
	}
	if err != nil || m.projectChat.byDir == nil {
		m.projectChat.byDir = make(map[string]projectChatPolicy)
	}
	m.projectChat.err = err
}

func (p projectChatPolicy) apply(i *Info) {
	if p.Alerts != nil {
		i.AlertsTo, i.AlertsSet = slices.Clone(*p.Alerts), true
	}
	if p.Interaction != nil {
		i.Interaction = *p.Interaction
	}
	if mode, ok := p.Modes[i.Provider]; ok {
		i.Mode = mode
	}
}

func (m *Manager) registerChat(s *Session) {
	m.projectChat.mu.Lock()
	defer m.projectChat.mu.Unlock()
	s.mu.Lock()
	if !s.quiet {
		dir := projectChatDir(s.info)
		policy := m.projectChat.byDir[dir]
		// Older project chats cached the first chat's device as a subscription.
		// Real project edits (including mute) are saved separately in policy.
		inherited := s.info.ProjectSettings && len(s.info.AlertsTo) == 1 && m.projectChat.err == nil
		s.info.ProjectSettings = dir != ""
		if dir != "" && policy.Alerts == nil && (!s.info.AlertsSet || inherited) {
			s.info.AlertsTo = []string{firstNonEmpty(s.info.Origin, SelfDevice)}
			s.info.AlertsSet = true
		}
		policy.apply(&s.info)
		s.info.Requests = m.requestCounts(requestScope(s.info))
	}
	if s.info.CPU == "" && cpushare.Supported() {
		s.info.CPU = cpushare.Default
	}
	id := s.info.ID
	s.mu.Unlock()
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
}

// editProjectChatPolicy saves before updating the project's current chats. Registration
// shares the lock so a chat created concurrently cannot miss the update.
func (m *Manager) editProjectChatPolicy(dir string, edit func(*projectChatPolicy), apply func(*Session, *Info)) ([]*Session, error) {
	m.projectChat.mu.Lock()
	defer m.projectChat.mu.Unlock()
	if m.projectChat.err != nil {
		return nil, m.projectChat.err
	}
	policy, existed := m.projectChat.byDir[dir]
	edit(&policy)
	old := m.projectChat.byDir[dir]
	m.projectChat.byDir[dir] = policy
	data, err := json.Marshal(m.projectChat.byDir)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(m.projectChatPolicyFile()), 0o700)
	}
	if err == nil {
		err = writeAtomic(m.projectChatPolicyFile(), data)
	}
	if err != nil {
		if existed {
			m.projectChat.byDir[dir] = old
		} else {
			delete(m.projectChat.byDir, dir)
		}
		return nil, err
	}
	m.mu.Lock()
	var sessions []*Session
	for _, s := range m.sessions {
		if !s.quiet && projectChatDir(s.Info()) == dir {
			sessions = append(sessions, s)
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.updateQuiet(func(i *Info) { apply(s, i) })
	}
	return sessions, nil
}

func (m *Manager) configureProjectChat(s *Session, req ConfigRequest) error {
	if req.Mode == nil && req.Interaction == nil {
		return nil
	}
	info := s.Info()
	dir := projectChatDir(info)
	if s.quiet || dir == "" {
		if req.Interaction != nil {
			s.update(func(i *Info) { i.Interaction = *req.Interaction })
			m.recheckQuestions(s)
		}
		return nil
	}
	sessions, err := m.editProjectChatPolicy(dir, func(p *projectChatPolicy) {
		if req.Mode != nil {
			modes := make(map[string]string, len(p.Modes)+1)
			for provider, mode := range p.Modes {
				modes[provider] = mode
			}
			modes[info.Provider] = *req.Mode
			p.Modes = modes
		}
		if req.Interaction != nil {
			p.Interaction = req.Interaction
		}
	}, func(other *Session, i *Info) {
		if req.Mode != nil && i.Provider == info.Provider && i.Mode != *req.Mode {
			// An in-flight turn keeps its existing mode. Apply the shared setting to
			// the driver before its next turn, including one that wakes from sleep.
			if i.busy() && i.ActiveMode == "" {
				i.ActiveMode = firstNonEmpty(i.Mode, "default")
			}
			i.Mode = *req.Mode
			other.projectModePending = true
		}
		if req.Interaction != nil {
			i.Interaction = *req.Interaction
		}
	})
	if err != nil {
		return err
	}
	if req.Interaction != nil {
		for _, other := range sessions {
			m.recheckQuestions(other)
		}
	}
	return nil
}

func (m *Manager) applyProjectMode(ctx context.Context, s *Session, d driver) error {
	s.mu.Lock()
	pending, info := s.projectModePending, s.info
	s.mu.Unlock()
	dir := projectChatDir(info)
	if s.quiet || dir == "" {
		return nil
	}
	m.projectChat.mu.Lock()
	mode, shared := m.projectChat.byDir[dir].Modes[info.Provider]
	m.projectChat.mu.Unlock()
	if !shared || !pending && mode == info.Mode {
		return nil
	}
	if mode != "" && mode != CoveyYOLO {
		if err := d.configure(ctx, "mode", mode); err != nil {
			return err
		}
	}
	m.projectChat.mu.Lock()
	defer m.projectChat.mu.Unlock()
	s.updateQuiet(func(i *Info) {
		if m.projectChat.byDir[dir].Modes[i.Provider] == mode {
			i.Mode = mode
			s.projectModePending = false
			i.ActiveMode = ""
		}
	})
	return nil
}

func (m *Manager) recheckQuestions(s *Session) {
	s.mu.Lock()
	var open []Item
	for _, it := range s.items {
		if it.Request != nil && it.Request.State == "open" && it.Request.Kind == RequestQuestion {
			open = append(open, cloneItem(*it))
		}
	}
	s.mu.Unlock()
	for _, it := range open {
		m.autoAnswer(s, it)
	}
}

func (m *Manager) approveWaiting(s *Session) {
	s.mu.Lock()
	var open []Item
	for _, it := range s.items {
		if it.Request != nil && !it.Request.requireOwner && it.Request.State == "open" && it.Request.Kind == RequestPermission {
			open = append(open, cloneItem(*it))
		}
	}
	id := s.info.ID
	s.mu.Unlock()
	for _, it := range open {
		for _, c := range it.Request.Choices {
			if c.Kind == "allow" {
				_ = m.Answer(id, Answer{Request: it.ID, Choice: c.ID})
				break
			}
		}
	}
}
