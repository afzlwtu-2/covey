// The owner's auto-compact size: a chat compacts once its context reaches this many tokens, set per chat (Info.CompactTokens) or for every chat on a sign-in profile (Settings.CompactTokens). Claude Code and Codex get it as their own limit, so they also compact in the middle of a long turn; Covey checks it between turns for every agent (compactDue).
package agentchat

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// minCompactTokens keeps a limit above what an agent needs for its instructions and tools;
	// Claude Code accepts no window under 100k, which compacts at 67k.
	minCompactTokens = 70_000
	maxCompactTokens = 10_000_000
	// compactAgentsOwn as a chat's CompactTokens: the agent's own point, whatever the profile says.
	compactAgentsOwn = -1
	// claudeCompactReserve is how far below its window Claude Code compacts (its output reserve
	// and buffer; get_context_usage, Claude Code 2.1.358: a 220k window compacts at 187k).
	claudeCompactReserve = 33_000
	claudeCompactEnv     = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"
)

// compactLimiter is implemented by drivers that take the limit as the agent's own setting.
type compactLimiter interface {
	// setCompactLimit applies limit (0: the agent's own point); false means only a restarted
	// agent takes it.
	setCompactLimit(ctx context.Context, limit int64) bool
}

func checkCompactTokens(n int64, chat bool) error {
	if n == 0 || chat && n == compactAgentsOwn || n >= minCompactTokens && n <= maxCompactTokens {
		return nil
	}
	return fmt.Errorf("%w: the auto-compact size is at least %s tokens", ErrBadRequest, shortCount(minCompactTokens))
}

// profileLabel is the profile a chat's sign-in belongs to: seats of one account share it, and
// a borrowed seat keeps it although each borrowing gets a new local name.
func (m *Manager) profileLabel(provider, account string) string {
	a := Account{Provider: provider, Account: account}
	if b := m.borrowed(provider, account); b != nil {
		a.SourceAccount = b.Name
	}
	return seatLabel(a, m.seatMetas()[leaseKey(provider, account)])
}

func compactProfileKey(provider, label string) string {
	return loginFamily(provider) + "/" + strings.ToLower(label)
}

// compactLimitOf is the limit that applies to a chat: its own, else its profile's, else 0.
func (m *Manager) compactLimitOf(i Info) int64 {
	switch {
	case i.CompactTokens > 0:
		return i.CompactTokens
	case i.CompactTokens == compactAgentsOwn:
		return 0
	}
	set := m.Settings()
	if len(set.CompactTokens) == 0 {
		return 0
	}
	return set.CompactTokens[compactProfileKey(i.Provider, m.profileLabel(i.Provider, i.Account))]
}

// clampCompactPoint shows the owner's limit as the point the context fills up to.
func clampCompactPoint(i *Info) {
	if u := i.Usage; u != nil && i.CompactLimit > 0 && (u.ContextSize <= 0 || i.CompactLimit < u.ContextSize) &&
		(u.ContextCompactAt <= 0 || u.ContextCompactAt > i.CompactLimit) {
		u := *u
		u.ContextCompactAt = i.CompactLimit
		i.Usage = &u
	}
}

// refreshCompactLimit works out the chat's limit again and gives a running agent the new one.
func (m *Manager) refreshCompactLimit(s *Session) {
	limit := m.compactLimitOf(s.Info())
	if s.Info().CompactLimit == limit {
		return
	}
	s.updateQuiet(func(i *Info) {
		i.CompactLimit = limit
		if i.Usage != nil {
			u := *i.Usage
			u.ContextCompactAt = 0 // the agent's own point comes back from what it last said
			i.Usage = &u
		}
	})
	if c, ok := s.driver().(compactLimiter); ok {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c.setCompactLimit(ctx, limit)
		}()
	}
}

// ProfileCompact is a profile's auto-compact size on this device (0: the agent's own).
type ProfileCompact struct {
	Profile string `json:"profile"`
	Tokens  int64  `json:"tokens"`
}

func (m *Manager) profileCompact(provider, account string) ProfileCompact {
	label := m.profileLabel(provider, account)
	return ProfileCompact{Profile: label, Tokens: m.Settings().CompactTokens[compactProfileKey(provider, label)]}
}

// SetProfileCompact sets the size for every chat on the sign-in's profile and applies it to
// the open ones.
func (m *Manager) SetProfileCompact(provider, account string, tokens int64) (ProfileCompact, error) {
	if _, err := m.provider(provider); err != nil {
		return ProfileCompact{}, err
	}
	if err := checkCompactTokens(tokens, false); err != nil {
		return ProfileCompact{}, err
	}
	set := m.Settings()
	all := map[string]int64{}
	for k, v := range set.CompactTokens {
		all[k] = v
	}
	key := compactProfileKey(provider, m.profileLabel(provider, account))
	if tokens == 0 {
		delete(all, key)
	} else {
		all[key] = tokens
	}
	set.CompactTokens = all
	if err := m.SaveSettings(set); err != nil {
		return ProfileCompact{}, err
	}
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		m.refreshCompactLimit(s)
	}
	return m.profileCompact(provider, account), nil
}

func (m *Manager) compactLimitRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/compact-limit", func(w http.ResponseWriter, r *http.Request) {
		send(w, m.profileCompact(r.URL.Query().Get("provider"), r.URL.Query().Get("account")))
	})
	mux.HandleFunc("POST "+Prefix+"/compact-limit", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
			Account  string `json:"account"`
			Tokens   int64  `json:"tokens"`
		}
		if !decode(w, r, &req) {
			return
		}
		res, err := m.SetProfileCompact(req.Provider, req.Account, req.Tokens)
		reply(w, res, err)
	})
}

// --- Claude Code ---

// claudeCompactWindow is the window that makes Claude Code compact at limit ("" for its own).
func claudeCompactWindow(limit int64) string {
	if limit <= 0 {
		return ""
	}
	return strconv.FormatInt(limit+claudeCompactReserve, 10)
}

// setCompactLimit changes the running Claude Code's window; the turn in progress follows it too.
func (d *claudeDriver) setCompactLimit(ctx context.Context, limit int64) bool {
	err := d.control(ctx, map[string]any{"subtype": "apply_flag_settings",
		"settings": map[string]any{"env": map[string]string{claudeCompactEnv: claudeCompactWindow(limit)}}}, nil)
	if err != nil {
		return false
	}
	d.readCompactPoint()
	return true
}

// --- Codex ---

// setCompactLimit: Codex fixes a thread's limit when it loads the thread, so an idle agent is
// restarted before its next turn (restartForCompact).
func (d *codexDriver) setCompactLimit(context.Context, int64) bool { return false }

// restartForCompact stops an idle Codex that still runs with another limit; the caller holds
// s.busy and starts it again. Background work keeps it: Covey's own check applies meanwhile.
func (m *Manager) restartForCompact(s *Session) {
	d, ok := s.driver().(*codexDriver)
	if !ok {
		return
	}
	info := s.Info()
	if d.compactOwn != info.CompactLimit && !info.busy() && info.Background == 0 {
		s.stopDriver()
	}
}
