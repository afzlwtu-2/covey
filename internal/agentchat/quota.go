// Usage limits per agent account (5-hour, weekly and other windows with reset times), read from each CLI itself: Claude's get_usage and rate-limit events, Codex's account/rateLimits, and a provider's usage command.
package agentchat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limits are read only on the device that runs the agents. While any device shows them (asked
// within quotaInterest), it reads every sign-in's limits once per QuotaEvery and answers every
// device, its own app included, from that readout, so ten devices watching cost one read.
var (
	QuotaEvery = 2 * time.Minute
	// quotaStale: an older readout is read again when asked (the background read is not running).
	quotaStale = QuotaEvery + 30*time.Second
	// agyQuotaEvery is how often Antigravity's limits are read in the background: every
	// `agy usage` starts all of the owner's MCP servers (about 30 s of CPU) and has no switch
	// to skip them.
	agyQuotaEvery = 10 * time.Minute
	// quotaFresh: a refresh asked on this device reuses a readout this young.
	quotaFresh = 30 * time.Second
	// quotaInterest: how long after the last ask the background reads go on.
	quotaInterest = 10 * time.Minute
)

// quotaAge is how old a reused readout may be: a refresh from this device's own app wants a
// new one; anything else (other devices included) gets the shared one.
func quotaAge(refresh bool) time.Duration {
	if refresh {
		return quotaFresh
	}
	return quotaStale
}

// WantQuota notes that a device is showing limits, which keeps the background reads going.
func (m *Manager) WantQuota() {
	m.quotaMu.Lock()
	m.quotaWanted = time.Now()
	m.quotaMu.Unlock()
}

// runQuotas reads every sign-in's limits once per QuotaEvery while any device shows them.
func (m *Manager) runQuotas(ctx context.Context) {
	tick := time.NewTicker(QuotaEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.quotaMu.Lock()
			wanted := time.Since(m.quotaWanted) < quotaInterest
			m.quotaMu.Unlock()
			if wanted && !m.custodyOnly() { // a Server Agent reads nothing
				// Just under the interval, so each tick reads again.
				m.accounts(QuotaEvery - 10*time.Second)
			}
		}
	}
}

// cachedQuota returns key's readout when it is younger than maxAge, and otherwise reads it,
// once: devices asking while a read runs wait for that read. A failed read keeps the last
// good limits, with the error.
func (m *Manager) cachedQuota(key string, maxAge time.Duration, read func() Quota) Quota {
	goodAge := maxAge // how old a readout without an error may be
	if provider, _ := quotaKeyParts(key); provider == "agy" && maxAge > quotaFresh {
		goodAge = max(maxAge, agyQuotaEvery) // the owner's own refresh still reads now
	}
	m.quotaMu.Lock()
	for {
		q, ok := m.quotas[key]
		age := maxAge
		if q.Error == "" {
			age = goodAge
		}
		if ok && time.Since(m.quotaChecked[key]) < age {
			m.quotaMu.Unlock()
			return q
		}
		wait := m.quotaFlight[key]
		if wait == nil {
			break
		}
		m.quotaMu.Unlock()
		<-wait
		m.quotaMu.Lock()
		maxAge, goodAge = time.Hour, time.Hour // that read is the answer, whatever it found
	}
	done := make(chan struct{})
	m.quotaFlight[key] = done
	m.quotaMu.Unlock()
	q := read()
	m.quotaMu.Lock()
	if old, ok := m.quotas[key]; ok && q.Error != "" && len(old.Limits) > 0 {
		old.Error = q.Error
		q = old
	}
	m.quotas[key] = q
	m.quotaChecked[key] = time.Now()
	m.quotaNewsLocked()
	delete(m.quotaFlight, key)
	close(done)
	m.quotaMu.Unlock()
	m.shareLimits(key, q.Limits)
	return q
}

// quotaKeyParts splits a readout's key: "provider/account" for a sign-in, "provider" for an
// agent's default sign-in read per agent.
func quotaKeyParts(key string) (provider, account string) {
	if i := strings.IndexByte(key, '/'); i >= 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

// shareLimits gives every chat on that sign-in the readout's windows (Info.AccountLimits), so a
// chat shows its sign-in's limits as soon as it opens, before the agent reports its own.
func (m *Manager) shareLimits(key string, limits []Limit) {
	if len(limits) == 0 {
		return
	}
	provider, account := quotaKeyParts(key)
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.setAccountLimits(provider, account, limits)
	}
}

// cachedLimits is the last readout's windows for a sign-in, without reading.
func (m *Manager) cachedLimits(provider, account string) []Limit {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	if q, ok := m.quotas[accountKey(provider, account)]; ok && len(q.Limits) > 0 {
		return q.Limits
	}
	if account == "" {
		if q, ok := m.quotas[provider]; ok && len(q.Limits) > 0 {
			return q.Limits
		}
	}
	return nil
}

// quotaNewsLocked wakes the devices waiting for a newer readout (quotaMu held).
func (m *Manager) quotaNewsLocked() {
	m.quotaSeq++
	close(m.quotaNews)
	m.quotaNews = make(chan struct{})
}

// QuotaSeq is the number of the latest readout.
func (m *Manager) QuotaSeq() int64 {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	return m.quotaSeq
}

// WaitQuota waits until a readout newer than seq exists, wait passes or ctx ends, so another
// device's limits refresh as soon as this one reads them again. Reads finish at once in a
// batch, so it lingers briefly for the rest of the batch.
func (m *Manager) WaitQuota(ctx context.Context, seq int64, wait time.Duration) {
	m.quotaMu.Lock()
	news, cur := m.quotaNews, m.quotaSeq
	m.quotaMu.Unlock()
	if cur != seq {
		return
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-news:
	case <-t.C:
		return
	case <-ctx.Done():
		return
	}
	// The other sign-ins of the same pass land within moments.
	for {
		m.quotaMu.Lock()
		flying := len(m.quotaFlight)
		m.quotaMu.Unlock()
		if flying == 0 {
			return
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-t.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// Quotas returns the usage limits of every installed agent that reports them.
func (m *Manager) Quotas(refresh bool) []Quota {
	if m.custodyOnly() {
		return []Quota{} // a Server Agent has no sign-in of its own to read: see AccountQuotas
	}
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
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := m.cachedQuota(p.ID, quotaAge(refresh), func() Quota {
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				return m.readQuota(ctx, p)
			})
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
// its accounts (sign-ins Covey holds, login wrappers, borrowed sign-ins).
func (m *Manager) AccountQuotas(refresh bool) []Quota {
	var out []Quota
	for _, a := range m.accounts(quotaAge(refresh)) {
		if a.Quota == nil {
			continue
		}
		q := *a.Quota
		q.Provider, q.Account, q.Active = a.Provider, a.Account, a.Active
		q.Group, q.BorrowedFrom, q.LentTo, q.HoldState = a.Group, a.BorrowedFrom, a.LentTo, a.HoldState
		q.SeatAccount, q.Seat = a.SeatAccount, a.Seat
		if q.Name == "" || (a.Account != "" && !strings.Contains(q.Name, a.Account)) {
			q.Name = a.Name
		}
		out = append(out, q)
	}
	return out
}

// CachedAccountQuotas returns the latest in-memory quota readouts for accts without
// blocking on any agent or network probe, so GET /v1/chat can display limits at once.
func (m *Manager) CachedAccountQuotas(accts []Account) []Quota {
	m.quotaMu.Lock()
	snap := make(map[string]Quota, len(m.quotas))
	for k, v := range m.quotas {
		if v.Updated > 0 {
			snap[k] = v
		}
	}
	m.quotaMu.Unlock()
	set := m.Settings()
	custody := set.ServerAgent()
	if len(snap) == 0 && !custody {
		return nil
	}
	groups := m.ProfileGroups()
	var out []Quota
	for _, a := range accts {
		q, ok := snap[accountKey(a.Provider, a.Account)]
		if custody {
			q, ok = m.custodyQuota(a.Provider, a.Account), true // the last reported reading, stale or empty
		}
		if !ok {
			continue
		}
		q.Provider, q.Account, q.Active = a.Provider, a.Account, a.Active
		q.SignIn = signInError(q.Error) && m.canSignInAgain(a)
		explicit := strings.TrimSpace(set.Accounts[accountKey(a.Provider, a.Account)].Group)
		if explicit != "" {
			q.Group = explicit
		} else {
			q.Group = InferProfileGroup(a.Provider, q.Plan, a.BorrowedFrom, a.HoldState, groups)
		}
		q.BorrowedFrom, q.LentTo, q.HoldState = a.BorrowedFrom, a.LentTo, a.HoldState
		q.SeatAccount, q.Seat = a.SeatAccount, a.Seat
		if q.Name == "" || (a.Account != "" && !strings.Contains(q.Name, a.Account)) {
			q.Name = a.Name
		}
		out = append(out, q)
	}
	return out
}

// noteLimits stores limits an agent reported during a chat under the sign-in the chat runs
// on (not the agent's default one), and gives them to every chat on that sign-in, so the
// chat screens and the Limits list show the same figures.
func (m *Manager) noteLimits(p Provider, account string, limits []Limit) {
	key := accountKey(p.ID, account)
	m.quotaMu.Lock()
	q := m.quotas[key]
	q.Provider, q.Account, q.Name, q.Error = p.ID, account, p.Name, ""
	q.Limits = mergeLimits(q.Limits, limits)
	q.Updated = time.Now().Unix()
	m.quotas[key] = q
	if account == "" {
		// The per-agent readout of the default sign-in (GET /quota without accounts).
		d := m.quotas[p.ID]
		d.Provider, d.Name, d.Error = p.ID, p.Name, ""
		d.Limits = mergeLimits(d.Limits, limits)
		d.Updated = q.Updated
		m.quotas[p.ID] = d
	}
	merged := slices.Clone(q.Limits)
	// Shown at once, but not a full readout (no plan): the next ask still reads.
	m.quotaNewsLocked()
	m.quotaMu.Unlock()
	m.shareLimits(key, merged)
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
	cmd, err := m.Launcher.command(ctx, p, dir, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--strict-mcp-config")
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
	if strings.HasPrefix(text, "{") {
		if l := parseLimits(json.RawMessage(text)); len(l) > 0 {
			return l, clipN(text, 2000), nil // JSON keeps the reset times
		}
	}
	return textLimits(text), clipN(text, 2000), nil
}

// textLimits reads "… 5-hour … 40% …" style lines from a usage command (one that prints
// JSON goes through parseLimits instead).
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
func parseLimits(raw json.RawMessage) []Limit { return readLimits(raw, false) }

// parseEventLimits reads a Claude rate_limit_event's rate_limit_info, whose "utilization" is a
// fraction of the window (0.38 is 38%) both at the top level and in its per-window
// "unifiedWindows" (Claude Code 2.1.3xx sends every window there, without rateLimitType).
func parseEventLimits(raw json.RawMessage) []Limit { return readLimits(raw, true) }

func readLimits(raw json.RawMessage, fraction bool) []Limit {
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
			if l, ok := limitFrom(name, x, fraction); ok {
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

func limitFrom(name string, x map[string]any, fraction bool) (Limit, bool) {
	var used float64
	found := false
	for _, k := range []string{"used_percentage", "usedPercent", "used_percent", "percent_used", "utilization"} {
		if f, ok := x[k].(float64); ok {
			used, found = f, true
			if k == "utilization" {
				if _, isEvent := x["rateLimitType"]; fraction || (isEvent && f <= 1) {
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
