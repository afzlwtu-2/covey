package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// ExternalSession is a session an agent keeps outside Covey: a run in a terminal or in
// another app. Covey cannot join the process that runs it, but it can continue the session
// (ACP session/load) in a thread of its own.
type ExternalSession struct {
	ProviderID string `json:"providerId"`
	SessionID  string `json:"sessionId"`
	Cwd        string `json:"cwd"`
	Title      string `json:"title,omitempty"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
	// Active: it changed in the last few minutes, so it is probably still open where it was
	// started; continuing it here runs it in two places at once.
	Active bool `json:"active,omitempty"`
}

// ExternalList is one page of GET providers/{id}/external.
type ExternalList struct {
	// Supported is false when the agent cannot list its sessions.
	Supported  bool              `json:"supported"`
	Sessions   []ExternalSession `json:"sessions"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

const (
	externalActiveWindow = 3 * time.Minute
	externalCacheFor     = 15 * time.Second
)

type externalCache struct {
	mu      sync.Mutex
	entries map[string]externalEntry
	busy    chan struct{} // at most two listing processes at a time
}

type externalEntry struct {
	at   time.Time
	list ExternalList
}

func (m *Manager) initParams() map[string]any {
	return map[string]any{
		"protocolVersion": acpProtocolVersion,
		// No fs or terminal capability: agents use their own tools, sandbox and permission
		// prompts inside the session directory; Covey never serves files outside it.
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "covey", "title": "Covey", "version": m.opts.ClientVersion},
	}
}

// threadFor is the Covey thread that continues an agent's session, or "".
func (m *Manager) threadFor(providerID, acpSessionID string) string {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.mu.Lock()
		s.ensureLoadedLocked()
		match := s.meta.ProviderID == providerID && s.meta.AcpSessionID == acpSessionID && s.meta.Status != "ended"
		id := s.meta.ID
		s.mu.Unlock()
		if match {
			return id
		}
	}
	return ""
}

// ExternalSessions lists one page of a provider's own sessions (newest first), leaving out the
// ones Covey runs. It starts the agent briefly; pages are cached for a few seconds.
func (m *Manager) ExternalSessions(ctx context.Context, providerID, cursor string) (ExternalList, error) {
	prov, ok := m.provider(providerID)
	if !ok {
		return ExternalList{}, errf(400, "unknown_provider", "unknown agent %q", providerID)
	}
	if len(cursor) > 256 {
		return ExternalList{}, errf(400, "invalid_cursor", "cursor too long")
	}
	settings := m.loadSettings()
	if !m.agentsEnabled(settings) {
		return ExternalList{}, errf(409, "agents_off", "agents are turned off on this device")
	}
	installed := lookPathIn(prov.Command, m.launchEnv()) != ""
	if !installed {
		return ExternalList{}, errf(409, "provider_not_installed", "%s", installHint(prov))
	}
	if !providerEnabled(settings, prov.ID, installed) {
		return ExternalList{}, errf(409, "provider_off", "%s is switched off on this device", prov.Label)
	}
	key := prov.ID + "\x00" + cursor
	c := &m.external
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && time.Since(e.at) < externalCacheFor {
		c.mu.Unlock()
		return m.withoutCovey(e.list), nil
	}
	if c.busy == nil {
		c.busy = make(chan struct{}, 2)
	}
	busy := c.busy
	c.mu.Unlock()
	select {
	case busy <- struct{}{}:
		defer func() { <-busy }()
	case <-ctx.Done():
		return ExternalList{}, ctx.Err()
	}
	list, err := m.listExternal(ctx, prov, cursor)
	if err != nil {
		return ExternalList{}, err
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]externalEntry{}
	}
	c.entries[key] = externalEntry{at: time.Now(), list: list}
	c.mu.Unlock()
	return m.withoutCovey(list), nil
}

func (m *Manager) withoutCovey(list ExternalList) ExternalList {
	out := list
	out.Sessions = make([]ExternalSession, 0, len(list.Sessions))
	for _, s := range list.Sessions {
		if m.threadFor(s.ProviderID, s.SessionID) == "" {
			out.Sessions = append(out.Sessions, s)
		}
	}
	return out
}

func (m *Manager) listExternal(ctx context.Context, prov Provider, cursor string) (ExternalList, error) {
	p, err := m.startProc(prov, m.Home(),
		func(p *agentProc, id json.RawMessage, method string, _ json.RawMessage) {
			p.conn.reply(id, nil, &rpcError{Code: rpcMethodNotFound, Message: "method not found: " + method})
		},
		func(*agentProc, string, json.RawMessage) {},
		func(*agentProc, error) {})
	if err != nil {
		return ExternalList{}, err
	}
	defer func() { go stopProc(p) }()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := p.conn.Call(ctx, "initialize", m.initParams(), &p.init); err != nil {
		return ExternalList{}, fmt.Errorf("the agent did not start ACP (initialize: %v)%s", err, p.stderr.hint())
	}
	if p.init.AgentCapabilities.SessionCapabilities.List == nil || !p.init.AgentCapabilities.LoadSession {
		return ExternalList{Sessions: []ExternalSession{}}, nil
	}
	params := map[string]any{}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var res struct {
		Sessions []struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
			Title     string `json:"title"`
			UpdatedAt string `json:"updatedAt"`
		} `json:"sessions"`
		NextCursor string `json:"nextCursor"`
	}
	if err := p.conn.Call(ctx, "session/list", params, &res); err != nil {
		return ExternalList{}, fmt.Errorf("the agent could not list its sessions: %v", err)
	}
	out := ExternalList{Supported: true, Sessions: make([]ExternalSession, 0, len(res.Sessions)), NextCursor: res.NextCursor}
	now := time.Now()
	for _, s := range res.Sessions {
		if s.SessionID == "" || s.Cwd == "" {
			continue
		}
		e := ExternalSession{ProviderID: prov.ID, SessionID: s.SessionID, Cwd: s.Cwd, Title: truncate(s.Title, 200), UpdatedAt: s.UpdatedAt}
		if t, err := time.Parse(time.RFC3339, s.UpdatedAt); err == nil && now.Sub(t) < externalActiveWindow {
			e.Active = true
		}
		out.Sessions = append(out.Sessions, e)
	}
	return out, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
