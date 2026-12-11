// Usage limits per agent account (5-hour, weekly and other windows with reset times), read from each CLI itself: Claude's get_usage and rate-limit events, Codex's account/rateLimits, and a provider's usage command.
package agentchat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QuotaTTL is how long a quota readout is reused before the CLI is asked again.
var QuotaTTL = 5 * time.Minute

// Quotas returns the usage limits of every installed agent that reports them.
func (m *Manager) Quotas(refresh bool) []Quota {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var out []Quota
	for _, ps := range m.Providers() {
		if !ps.Available {
			continue
		}
		p := ps.Provider
		if p.Protocol != ProtoClaude && p.Protocol != ProtoCodex && len(p.Usage) == 0 {
			continue
		}
		m.quotaMu.Lock()
		q, ok := m.quotas[p.ID]
		m.quotaMu.Unlock()
		if ok && !refresh && time.Since(time.Unix(q.Updated, 0)) < QuotaTTL {
			mu.Lock()
			out = append(out, q)
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			q := m.readQuota(ctx, p)
			m.quotaMu.Lock()
			if old, ok := m.quotas[p.ID]; ok && q.Error != "" && len(old.Limits) > 0 {
				// Keep the last good readout, with the error.
				old.Error = q.Error
				q = old
			} else {
				m.quotas[p.ID] = q
			}
			m.quotaMu.Unlock()
			mu.Lock()
			out = append(out, q)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out
}

// AccountQuotas returns every sign-in's usage limits: each agent's default sign-in and each of
// its accounts (aisw profiles, login wrappers, Antigravity accounts Covey holds).
func (m *Manager) AccountQuotas(refresh bool) []Quota {
	var out []Quota
	for _, a := range m.Accounts(refresh) {
		if a.Quota == nil {
			continue
		}
		q := *a.Quota
		q.Provider, q.Account, q.Active = a.Provider, a.Account, a.Active
		if q.Name == "" || (a.Account != "" && !strings.Contains(q.Name, a.Account)) {
			q.Name = a.Name
		}
		out = append(out, q)
	}
	return out
}

// noteLimits stores limits an agent reported during a chat.
func (m *Manager) noteLimits(p Provider, limits []Limit) {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	q := m.quotas[p.ID]
	q.Provider, q.Name, q.Error = p.ID, p.Name, ""
	q.Limits = mergeLimits(q.Limits, limits)
	q.Updated = time.Now().Unix()
	m.quotas[p.ID] = q
}

func (m *Manager) readQuota(ctx context.Context, p Provider) Quota {
	q := Quota{Provider: p.ID, Name: p.Name, Updated: time.Now().Unix()}
	home := envValue(m.Launcher.environ(), "HOME")
	var err error
	switch {
	case p.Protocol == ProtoClaude:
		q.Limits, q.Plan, err = m.claudeQuota(ctx, p, home)
	case p.Protocol == ProtoCodex:
		q.Limits, q.Plan, err = m.codexQuota(ctx, p, home)
	case p.ID == "agy":
		// The device's current sign-in; agyQuota explains an account Antigravity will not run.
		q.Limits, q.Text, err = m.agyQuota(ctx, p, "")
	default:
		q.Limits, q.Text, err = m.commandQuota(ctx, p, home)
	}
	if err != nil {
		q.Error = shortError(err)
	}
	return q
}

func (m *Manager) claudeQuota(ctx context.Context, p Provider, dir string) ([]Limit, string, error) {
	cmd, err := m.Launcher.command(ctx, p, dir, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	if err != nil {
		return nil, "", err
	}
	cmd.Env = filterEnv(cmd.Env, "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		_ = cmd.Wait()
	}()
	_, _ = io.WriteString(stdin, `{"type":"control_request","request_id":"u","request":{"subtype":"get_usage"}}`+"\n")
	dec := json.NewDecoder(stdout)
	for {
		var l struct {
			Type     string `json:"type"`
			Response struct {
				ID       string `json:"request_id"`
				Subtype  string `json:"subtype"`
				Error    string `json:"error"`
				Response struct {
					Plan      *string         `json:"subscription_type"`
					Available bool            `json:"rate_limits_available"`
					Limits    json.RawMessage `json:"rate_limits"`
				} `json:"response"`
			} `json:"response"`
		}
		if err := dec.Decode(&l); err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", fmt.Errorf("Claude Code gave no usage: %w", err)
		}
		if l.Type != "control_response" || l.Response.ID != "u" {
			continue
		}
		if l.Response.Subtype == "error" {
			return nil, "", fmt.Errorf("Claude Code: %s", l.Response.Error)
		}
		plan := ""
		if l.Response.Response.Plan != nil {
			plan = *l.Response.Response.Plan
		}
		limits := parseLimits(l.Response.Response.Limits)
		if len(limits) == 0 && !l.Response.Response.Available {
			return nil, plan, fmt.Errorf("this Claude sign-in does not report usage limits")
		}
		return limits, plan, nil
	}
}

func (m *Manager) codexQuota(ctx context.Context, p Provider, dir string) ([]Limit, string, error) {
	cmd, stdin, conn, closed, err := startCodex(ctx, m, p, dir, io.Discard, nil, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		<-closed
	}()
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

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
var percentRE = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`)

func (m *Manager) commandQuota(ctx context.Context, p Provider, dir string) ([]Limit, string, error) {
	up := Provider{ID: p.ID, Name: p.Name, Command: p.Usage, Env: p.Env}
	cmd, err := m.Launcher.command(ctx, up, dir)
	if err != nil {
		return nil, "", err
	}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(ansiRE.ReplaceAllString(string(out), ""))
	if err != nil && text == "" {
		return nil, "", err
	}
	if err != nil {
		return nil, "", fmt.Errorf("%s", lastLines(text, 3))
	}
	return textLimits(text), clipN(text, 2000), nil
}

// textLimits reads "… 5-hour … 40% …" style lines from a usage command.
func textLimits(text string) []Limit {
	var out []Limit
	for _, line := range strings.Split(text, "\n") {
		mm := percentRE.FindStringSubmatch(line)
		if mm == nil {
			continue
		}
		v, _ := strconv.ParseFloat(mm[1], 64)
		lower := strings.ToLower(line)
		used := v
		if strings.Contains(lower, "remaining") || strings.Contains(lower, "left") {
			used = 100 - v
		}
		w := ""
		switch {
		case strings.Contains(lower, "5h") || strings.Contains(lower, "5-hour") || strings.Contains(lower, "5 hour"):
			w = "5h"
		case strings.Contains(lower, "week"):
			w = "week"
		case strings.Contains(lower, "day"):
			w = "day"
		case strings.Contains(lower, "month"):
			w = "month"
		default:
			w = strings.TrimSpace(strings.Trim(percentRE.ReplaceAllString(line, ""), " :-|"))
			if len(w) > 24 {
				w = w[:24]
			}
		}
		out = append(out, Limit{Window: w, UsedPercent: used})
	}
	return out
}

// parseLimits reads usage windows from Claude's get_usage or rate_limit_event, whatever their
// exact shape: any object with a used percentage, named by its key or its type.
func parseLimits(raw json.RawMessage) []Limit {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []Limit
	var walk func(name string, v any)
	walk = func(name string, v any) {
		switch x := v.(type) {
		case map[string]any:
			if l, ok := limitFrom(name, x); ok {
				out = append(out, l)
				return
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(k, x[k])
			}
		case []any:
			for _, e := range x {
				walk(name, e)
			}
		}
	}
	walk("", v)
	return out
}

func limitFrom(name string, x map[string]any) (Limit, bool) {
	var used float64
	found := false
	for _, k := range []string{"used_percentage", "usedPercent", "used_percent", "percent_used", "utilization"} {
		if f, ok := x[k].(float64); ok {
			used, found = f, true
			if k == "utilization" && f <= 1 {
				if _, isEvent := x["rateLimitType"]; isEvent {
					used = f * 100
				}
			}
			break
		}
	}
	if !found {
		return Limit{}, false
	}
	if t, ok := x["rateLimitType"].(string); ok && t != "" {
		name = t
	} else if t, ok := x["window"].(string); ok && t != "" {
		name = t
	}
	l := Limit{Window: claudeWindow(name), UsedPercent: used}
	for _, k := range []string{"resets_at", "resetsAt", "reset_at", "resetAt"} {
		switch r := x[k].(type) {
		case float64:
			l.ResetsAt = int64(r)
			if l.ResetsAt > 1e12 {
				l.ResetsAt /= 1000
			}
		case string:
			if t, err := time.Parse(time.RFC3339, r); err == nil {
				l.ResetsAt = t.Unix()
			}
		}
		if l.ResetsAt != 0 {
			break
		}
	}
	return l, true
}

func claudeWindow(name string) string {
	switch name {
	case "five_hour", "5h", "session":
		return "5h"
	case "seven_day", "weekly", "week":
		return "week"
	case "seven_day_opus":
		return "week · Opus"
	case "seven_day_sonnet":
		return "week · Sonnet"
	case "":
		return "limit"
	}
	return strings.ReplaceAll(name, "_", " ")
}

// mergeLimits replaces windows in old with those in new.
func mergeLimits(old, new []Limit) []Limit {
	out := append([]Limit(nil), old...)
	for _, n := range new {
		replaced := false
		for i := range out {
			if out[i].Window == n.Window {
				out[i], replaced = n, true
			}
		}
		if !replaced {
			out = append(out, n)
		}
	}
	return out
}
