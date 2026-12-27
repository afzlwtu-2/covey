// Limits without starting a whole agent: a chat already running on the sign-in is asked for them over its own connection (Claude Code's get_usage, Codex's account/rateLimits/read), and `agy usage` runs from a small home of its own, so it starts none of the owner's MCP servers.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// limitReader is a driver whose running agent can be asked for its sign-in's limits, also
// during a turn. Antigravity's ACP server has no such request.
type limitReader interface {
	readLimits(ctx context.Context) (limits []Limit, plan string, err error)
}

// liveQuotaWait is how long a running chat has to answer before Covey starts a CLI instead.
var liveQuotaWait = 15 * time.Second

// claudeUsageReply is the answer to Claude Code's get_usage.
type claudeUsageReply struct {
	Plan      *string         `json:"subscription_type"`
	Available bool            `json:"rate_limits_available"`
	Limits    json.RawMessage `json:"rate_limits"`
}

func (u claudeUsageReply) read() ([]Limit, string, error) {
	plan := ""
	if u.Plan != nil {
		plan = *u.Plan
	}
	limits := parseLimits(u.Limits)
	if len(limits) == 0 && !u.Available {
		return nil, plan, errors.New("this Claude sign-in does not report usage limits")
	}
	return limits, plan, nil
}

func (d *claudeDriver) readLimits(ctx context.Context) ([]Limit, string, error) {
	var u claudeUsageReply
	if err := d.control(ctx, map[string]any{"subtype": "get_usage"}, &u); err != nil {
		return nil, "", err
	}
	return u.read()
}

func (d *codexDriver) readLimits(ctx context.Context) ([]Limit, string, error) {
	return codexReadLimits(ctx, d.rpc)
}

func codexReadLimits(ctx context.Context, conn *rpcConn) ([]Limit, string, error) {
	var rl struct {
		RateLimits json.RawMessage `json:"rateLimits"`
	}
	if err := conn.Call(ctx, "account/rateLimits/read", nil, &rl); err != nil {
		return nil, "", err
	}
	var plan struct {
		PlanType string `json:"planType"`
	}
	_ = json.Unmarshal(rl.RateLimits, &plan)
	return codexLimits(rl.RateLimits), plan.PlanType, nil
}

// liveQuota asks a chat running on (p, account) for the sign-in's limits, an idle one first.
// It reports false when none runs or answers: the caller then starts the CLI.
func (m *Manager) liveQuota(ctx context.Context, p Provider, account string) (Quota, bool) {
	if l := m.login(p.ID, account); account != "" && l != nil && len(l.Usage) > 0 {
		return Quota{}, false // its own usage command knows the account behind the wrapper
	}
	var ask limitReader
	m.mu.Lock()
	for _, s := range m.sessions {
		s.mu.Lock()
		r, ok := s.drv.(limitReader)
		mine := ok && s.info.Live && s.info.Provider == p.ID && s.info.Account == account
		idle := s.info.Status == StatusIdle
		s.mu.Unlock()
		if mine && (ask == nil || idle) {
			ask = r
		}
	}
	m.mu.Unlock()
	if ask == nil {
		return Quota{}, false
	}
	c, cancel := context.WithTimeout(ctx, liveQuotaWait)
	defer cancel()
	limits, plan, err := ask.readLimits(c)
	if err != nil || len(limits) == 0 {
		return Quota{}, false
	}
	q := Quota{Provider: p.ID, Account: account, Name: p.Name, Limits: limits, Plan: plan, Updated: time.Now().Unix()}
	if account != "" {
		q.Name += " · " + account
	}
	return q, true
}

// agyUsageHome is a home folder for `agy usage` alone. The account comes through the private
// keyring, not the home, and with no MCP configuration there the read takes about a second of
// CPU instead of thirty. The installation ID is the device's own.
func (m *Manager) agyUsageHome() (string, error) {
	home := filepath.Join(m.State, "agentchat", "agy-usage-home")
	rel := filepath.Join(".gemini", "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(home, rel), 0o700); err != nil {
		return "", err
	}
	id := filepath.Join(rel, "installation_id")
	if !fileExists(filepath.Join(home, id)) {
		if b, err := os.ReadFile(filepath.Join(m.home(), id)); err == nil {
			_ = os.WriteFile(filepath.Join(home, id), b, 0o600)
		}
	}
	return home, nil
}
