// Agent accounts: aisw profiles per agent (Codex through its own CODEX_HOME, Antigravity through a guarded global aisw switch), their usage limits, and the device's agent-chat settings (warm-up, refill alerts, failover order).
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Account is one sign-in of an agent: an aisw profile, or the agent's own default sign-in.
type Account struct {
	Provider string `json:"provider"`
	Account  string `json:"account"` // aisw profile name; empty is the default sign-in
	Name     string `json:"name"`    // for display: "Codex · gem"
	Active   bool   `json:"active"`  // aisw's active profile (what a terminal uses)
	// Warmup is whether Covey starts this account's 5-hour window as soon as it is free.
	Warmup        bool   `json:"warmup"`
	CanWarmup     bool   `json:"can_warmup"`
	Alerts        bool   `json:"alerts"` // notify when a 5-hour or weekly window is full again
	Quota         *Quota `json:"quota,omitempty"`
	LastWarmup    int64  `json:"last_warmup,omitempty"`    // unix seconds
	WarmupUntil   int64  `json:"warmup_until,omitempty"`   // the window Covey started ends then
	NextCheck     int64  `json:"next_check,omitempty"`     // unix seconds
	WarmupError   string `json:"warmup_error,omitempty"`   // the last warm-up's failure
	GlobalSwitch  bool   `json:"global_switch,omitempty"`  // using it switches aisw for the whole device
	SwitchBlocked string `json:"switch_blocked,omitempty"` // why it cannot be switched to now
	Covey         bool   `json:"covey,omitempty"`          // signed in through Covey (Antigravity), not aisw
}

// AccountPrefs are the owner's choices for one account.
type AccountPrefs struct {
	Warmup *bool `json:"warmup,omitempty"`
	Alerts *bool `json:"alerts,omitempty"`
}

// Target is one step of the failover order.
type Target struct {
	Provider string `json:"provider"`
	Account  string `json:"account,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

// Settings are this device's agent-chat settings.
type Settings struct {
	Accounts map[string]AccountPrefs `json:"accounts,omitempty"` // key provider/account
	// Failover is the order work moves through when a chat's account hits a usage limit.
	// Empty means: the same agent's other accounts, then the other agents.
	Failover []Target `json:"failover,omitempty"`
	// Interaction overrides ~/.agent-mode for chats: attended, unattended or empty.
	Interaction string `json:"interaction,omitempty"`
	// AnswerAfter is how long an attended chat's question waits before the default answer (seconds).
	AnswerAfter int `json:"answer_after,omitempty"`
	// WarmupModels names the cheapest model per agent (and per Antigravity group: agy/gemini, agy/3p).
	WarmupModels map[string]string `json:"warmup_models,omitempty"`
	// Logins are extra sign-ins: an agent run through a wrapper (`ch run --`) or with its own
	// configuration folder (CLAUDE_CONFIG_DIR, CODEX_HOME), so several run side by side.
	Logins []Login `json:"logins,omitempty"`
	// SmokeChecks runs a two-turn check chat when an agent CLI's version changes (default on,
	// except on Android where it is opt-in to save battery).
	SmokeChecks *bool `json:"smoke_checks,omitempty"`
	// Warmups switches every warm-up ping off at once (each account also has its own switch).
	Warmups *bool `json:"warmups,omitempty"`
}

// WarmupsEnabled reports the global warm-up switch (default on, except on Android).
func (s Settings) WarmupsEnabled() bool { return boolOr(s.Warmups, runtime.GOOS != "android") }

// SmokeEnabled reports whether protocol checks run after CLI updates.
func (s Settings) SmokeEnabled() bool { return boolOr(s.SmokeChecks, runtime.GOOS != "android") }

func accountKey(provider, account string) string { return provider + "/" + account }

func (m *Manager) settingsFile() string { return filepath.Join(m.State, "agentchat", "settings.json") }

// Settings returns the device's agent-chat settings.
func (m *Manager) Settings() Settings {
	m.setMu.Lock()
	defer m.setMu.Unlock()
	var s Settings
	if b, err := os.ReadFile(m.settingsFile()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// SaveSettings replaces the device's agent-chat settings.
func (m *Manager) SaveSettings(s Settings) error {
	switch s.Interaction {
	case "", ModeAttended, ModeUnattended:
	default:
		return fmt.Errorf("%w: interaction is attended, unattended or empty", ErrBadRequest)
	}
	if s.AnswerAfter < 0 || s.AnswerAfter > 3600 {
		return fmt.Errorf("%w: answer_after is 0 to 3600 seconds", ErrBadRequest)
	}
	saved := s.Logins[:0:0]
	for _, l := range s.Logins {
		if l.Detected {
			continue // found on the device each time, not stored
		}
		if err := m.checkLogin(l); err != nil {
			return err
		}
		saved = append(saved, l)
	}
	s.Logins = saved
	for _, t := range s.Failover {
		if _, err := m.provider(t.Provider); err != nil {
			return fmt.Errorf("%w: unknown agent %q in the failover order", ErrBadRequest, t.Provider)
		}
	}
	m.setMu.Lock()
	defer m.setMu.Unlock()
	b, _ := json.MarshalIndent(s, "", " ")
	if err := os.MkdirAll(filepath.Dir(m.settingsFile()), 0o700); err != nil {
		return err
	}
	err := writeAtomic(m.settingsFile(), b)
	m.wakeKeeper()
	return err
}

// aiswTool maps Covey provider IDs to aisw tool names (`aisw use <tool>`) and back (aisw list --json keys).
var aiswTool = map[string]struct{ use, list string }{
	"codex":  {"codex", "codex"},
	"agy":    {"antigravity", "agy"},
	"claude": {"claude", "claude"},
	"gemini": {"gemini", "gemini"},
}

type aiswList map[string]struct {
	Active   *string `json:"active"`
	Profiles []struct {
		Name string `json:"name"`
	} `json:"profiles"`
}

// aisw returns aisw's profiles (cached briefly); nil when aisw is not installed.
func (m *Manager) aisw(ctx context.Context) aiswList {
	m.acctMu.Lock()
	if m.aiswCache != nil && time.Since(m.aiswAt) < time.Minute {
		l := m.aiswCache
		m.acctMu.Unlock()
		return l
	}
	m.acctMu.Unlock()
	if m.Launcher.lookPath("aisw") == "" {
		return nil
	}
	out, err := m.runTool(ctx, "aisw", "list", "--json", "--non-interactive")
	if err != nil {
		return nil
	}
	var l aiswList
	if json.Unmarshal([]byte(out), &l) != nil {
		return nil
	}
	m.acctMu.Lock()
	m.aiswCache, m.aiswAt = l, time.Now()
	m.acctMu.Unlock()
	return l
}

func (m *Manager) forgetAisw() {
	m.acctMu.Lock()
	m.aiswCache = nil
	m.acctMu.Unlock()
}

// runTool runs a program from the agents' PATH in HOME.
func (m *Manager) runTool(ctx context.Context, name string, args ...string) (string, error) {
	home := envValue(m.Launcher.environ(), "HOME")
	cmd, err := m.Launcher.command(ctx, Provider{ID: name, Name: name, Command: []string{name}}, home, args...)
	if err != nil {
		return "", err
	}
	b, err := cmd.Output()
	if err != nil {
		var ee interface{ ExitCode() int }
		if errors.As(err, &ee) {
			return string(b), fmt.Errorf("%s %s failed", name, strings.Join(args, " "))
		}
		return string(b), err
	}
	return string(b), nil
}

// Accounts lists every installed agent's sign-ins with their limits and the owner's settings.
func (m *Manager) Accounts(refresh bool) []Account {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out := m.accountList(ctx)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := m.accountQuota(ctx, out[i].Provider, out[i].Account, refresh)
			out[i].Quota = &q
		}()
	}
	wg.Wait()
	return out
}

// accountList lists the accounts with the owner's settings, without reading limits.
func (m *Manager) accountList(ctx context.Context) []Account {
	set := m.Settings()
	list := m.aisw(ctx)
	st := m.keeperState()
	var out []Account
	for _, ps := range m.Providers() {
		if !ps.Available {
			continue
		}
		p := ps.Provider
		names := []string{""}
		active := ""
		if t, ok := aiswTool[p.ID]; ok && list != nil {
			e := list[t.list]
			if len(e.Profiles) > 0 {
				names = names[:0]
				for _, pr := range e.Profiles {
					names = append(names, pr.Name)
				}
				sort.Strings(names)
			}
			if e.Active != nil {
				active = *e.Active
			}
		}
		for _, l := range m.logins(set) {
			if l.Provider == p.ID && !slices.Contains(names, l.Name) {
				names = append(names, l.Name)
			}
		}
		var covey []string
		if p.ID == "agy" {
			covey = m.coveyAgyAccounts()
			for _, n := range covey {
				if !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		}
		if p.Protocol != ProtoClaude && p.Protocol != ProtoCodex && len(p.Usage) == 0 && len(names) == 1 {
			// An agent without usage limits or accounts: nothing to show.
			continue
		}
		for _, n := range names {
			a := Account{Provider: p.ID, Account: n, Name: p.Name, Active: n != "" && n == active,
				CanWarmup: p.ID == "codex" || p.ID == "agy", Covey: slices.Contains(covey, n)}
			a.GlobalSwitch = n != "" && p.ID == "agy" && !a.Covey && m.Launcher.lookPath("dbus-daemon") == ""
			if n != "" {
				a.Name += " · " + n
			}
			pref := set.Accounts[accountKey(p.ID, n)]
			a.Warmup = a.CanWarmup && boolOr(pref.Warmup, runtime.GOOS != "android")
			a.Alerts = boolOr(pref.Alerts, runtime.GOOS != "android")
			if ks := st[accountKey(p.ID, n)]; ks != nil {
				a.LastWarmup, a.WarmupError, a.NextCheck = ks.Warmed, ks.WarmupError, ks.NextCheck
				for _, until := range ks.Receipts {
					a.WarmupUntil = max(a.WarmupUntil, until)
				}
			}
			if a.GlobalSwitch && !a.Active {
				if busy := m.agyBusy(); busy != "" {
					a.SwitchBlocked = busy
				}
			}
			out = append(out, a)
		}
	}
	return out
}

func boolOr(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

// accountQuota reads (or reuses) one account's limits.
func (m *Manager) accountQuota(ctx context.Context, provider, account string, refresh bool) Quota {
	key := accountKey(provider, account)
	m.quotaMu.Lock()
	q, ok := m.quotas[key]
	m.quotaMu.Unlock()
	if ok && !refresh && time.Since(time.Unix(q.Updated, 0)) < QuotaTTL {
		return q
	}
	p, err := m.provider(provider)
	if err != nil {
		return Quota{Provider: provider, Account: account, Error: err.Error(), Updated: time.Now().Unix()}
	}
	q = m.readAccountQuota(ctx, p, account)
	m.quotaMu.Lock()
	if old, ok := m.quotas[key]; ok && q.Error != "" && len(old.Limits) > 0 {
		old.Error = q.Error
		q = old
	}
	m.quotas[key] = q
	m.quotaMu.Unlock()
	return q
}

func (m *Manager) readAccountQuota(ctx context.Context, p Provider, account string) Quota {
	q := Quota{Provider: p.ID, Account: account, Name: p.Name, Updated: time.Now().Unix()}
	if account != "" {
		q.Name += " · " + account
	}
	home := envValue(m.Launcher.environ(), "HOME")
	var err error
	switch {
	case account == "":
		if p.ID == "agy" {
			q.Limits, q.Text, err = m.agyQuota(ctx, p, account)
			break
		}
		return m.readQuota(ctx, p)
	case m.login(p.ID, account) != nil && len(m.login(p.ID, account).Usage) > 0:
		q.Limits, err = m.loginUsage(ctx, *m.login(p.ID, account))
	case m.login(p.ID, account) != nil:
		var ap Provider
		var done func()
		if ap, done, err = m.prepareAccount(ctx, p, account); err == nil {
			done()
			r := m.readQuota(ctx, ap)
			ap.finish()
			r.Account, r.Name = account, q.Name
			return r
		}
	case p.ID == "agy":
		q.Limits, q.Text, err = m.agyQuota(ctx, p, account)
	case p.Protocol == ProtoCodex:
		var ap Provider
		var done func()
		ap, done, err = m.prepareAccount(ctx, p, account)
		if err == nil {
			done()
			q.Limits, q.Plan, err = m.codexQuota(ctx, ap, home)
			ap.finish()
		}
	default:
		err = fmt.Errorf("Covey cannot read %s limits for aisw profiles", p.Name)
	}
	if err != nil {
		q.Error = shortError(err)
	}
	return q
}

// shortError keeps an error's first line (CLIs print whole HTTP bodies).
func shortError(err error) string {
	msg := firstLine(err.Error())
	if i := strings.Index(msg, "; content-type="); i > 0 {
		msg = msg[:i]
	}
	return clipN(msg, 240)
}

// prepareAccount returns the provider set up to run as account, and a release function to
// call once the agent has started. Codex profiles run with their own CODEX_HOME; Antigravity
// profiles need a device-wide aisw switch, which Covey makes only when no Antigravity process
// is running, so a live session never changes account under it.
func (m *Manager) prepareAccount(ctx context.Context, p Provider, account string) (Provider, func(), error) {
	noop := func() {}
	if account == "" {
		return p, noop, nil
	}
	if l := m.login(p.ID, account); l != nil {
		return m.applyLogin(p, *l), noop, nil
	}
	home := envValue(m.Launcher.environ(), "HOME")
	switch p.ID {
	case "codex":
		dir := filepath.Join(home, ".aisw", "profiles", "codex", account)
		if st, err := os.Stat(filepath.Join(dir, "auth.json")); err != nil || st.IsDir() {
			return p, noop, fmt.Errorf("%w: aisw has no signed-in Codex profile %q", ErrBadRequest, account)
		}
		p.Env = withEnv(p.Env, map[string]string{"CODEX_HOME": dir})
		return p, noop, nil
	case "agy":
		if m.agyActive(ctx) == account {
			return p, noop, nil // the device keyring already holds it
		}
		// Its own keyring lets it run beside other accounts; without dbus-daemon, fall back to
		// a guarded aisw switch.
		if env, hold, err := m.agyAccountEnv(ctx, account); err == nil {
			p.Env = withEnv(p.Env, env)
			p.hold = hold
			return p, noop, nil
		} else if errors.Is(err, ErrBadRequest) {
			return p, noop, err
		}
		m.agyMu.Lock()
		if err := m.useAgy(ctx, account); err != nil {
			m.agyMu.Unlock()
			return p, noop, err
		}
		return p, m.agyMu.Unlock, nil
	}
	return p, noop, fmt.Errorf("%w: Covey cannot run %s with aisw profile %q", ErrBadRequest, p.Name, account)
}

// agyActive is aisw's active Antigravity profile.
func (m *Manager) agyActive(ctx context.Context) string {
	m.forgetAisw()
	l := m.aisw(ctx)
	if l == nil {
		return ""
	}
	if a := l["agy"].Active; a != nil {
		return *a
	}
	return ""
}

// useAgy makes account aisw's active Antigravity profile. m.agyMu must be held.
func (m *Manager) useAgy(ctx context.Context, account string) error {
	if m.agyActive(ctx) == account {
		return nil
	}
	if busy := m.agyBusy(); busy != "" {
		return fmt.Errorf("%w: %s, so Covey will not switch Antigravity to %s now", ErrBadRequest, busy, account)
	}
	return m.switchAgy(ctx, account)
}

// switchAgy runs `aisw use antigravity` and checks the result. m.agyMu must be held.
func (m *Manager) switchAgy(ctx context.Context, account string) error {
	_, err := m.runTool(ctx, "aisw", "use", "antigravity", account, "--non-interactive", "--quiet")
	m.forgetAisw()
	got := m.agyActive(ctx)
	line, _ := json.Marshal(map[string]string{"aisw_switch": "antigravity", "to": account, "now": got})
	fmt.Fprintln(os.Stderr, string(line))
	if err != nil {
		return fmt.Errorf("aisw could not switch Antigravity to %s: %w", account, err)
	}
	if got != account {
		return fmt.Errorf("aisw did not switch Antigravity to %s", account)
	}
	return nil
}

// restoreAgy switches Antigravity back to the profile the device had before Covey switched it
// for a limit read or a warm-up. It does not wait for agy processes: Covey's own short agy
// command may leave helpers behind, and leaving the owner on another account is worse.
// m.agyMu must be held.
func (m *Manager) restoreAgy(orig string) {
	if orig == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if m.agyActive(ctx) == orig {
		return
	}
	for range 3 {
		if m.switchAgy(ctx, orig) == nil {
			_ = os.Remove(m.agyRestoreFile())
			return
		}
		time.Sleep(2 * time.Second)
	}
}

func (m *Manager) agyRestoreFile() string {
	return filepath.Join(m.State, "agentchat", "aisw-restore.json")
}

// markAgyRestore writes down the profile to return to before a temporary switch, so a Covey
// agent killed in between (a restart, a crash) restores it when it starts again.
func (m *Manager) markAgyRestore(orig string) {
	writeJSON(m.agyRestoreFile(), map[string]string{"antigravity": orig})
}

// recoverAgy finishes a temporary aisw switch that an earlier run did not undo.
func (m *Manager) recoverAgy() {
	var r map[string]string
	readJSON(m.agyRestoreFile(), &r)
	orig := r["antigravity"]
	if orig == "" {
		_ = os.Remove(m.agyRestoreFile())
		return
	}
	m.agyMu.Lock()
	defer m.agyMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if m.agyActive(ctx) == orig {
		_ = os.Remove(m.agyRestoreFile())
		return
	}
	m.restoreAgy(orig)
}

// agyBusy says why the Antigravity account cannot change now: an agy process is running.
func (m *Manager) agyBusy() string {
	if n := countProcs("agy"); n > 0 {
		return strconv.Itoa(n) + " Antigravity process" + plural(n) + " running"
	}
	return ""
}

func plural(n int) string {
	if n == 1 {
		return " is"
	}
	return "es are"
}

// countProcs counts this user's processes whose program is name (Linux /proc).
func countProcs(name string) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	n := 0
	self := os.Getpid()
	uid := os.Getuid()
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		if st, err := os.Stat(filepath.Join("/proc", e.Name())); err != nil || statUID(st) != uid {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil || len(b) == 0 {
			continue
		}
		argv := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		if filepath.Base(argv[0]) == name {
			n++
		}
	}
	return n
}

// agyQuota reads `agy usage --json` for an account (switching aisw briefly when it is not active).
func (m *Manager) agyQuota(ctx context.Context, p Provider, account string) ([]Limit, string, error) {
	run := func() ([]Limit, string, error) {
		cmd, err := m.Launcher.command(ctx, Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: p.Env},
			envValue(m.Launcher.environ(), "HOME"), "usage", "--json")
		if err != nil {
			return nil, "", err
		}
		b, err := cmd.CombinedOutput()
		text := strings.TrimSpace(ansiRE.ReplaceAllString(string(b), ""))
		if i := strings.IndexByte(text, '{'); i >= 0 {
			if limits := agyLimits([]byte(text[i:])); len(limits) > 0 {
				return limits, "", nil
			}
		}
		if err == nil {
			err = errors.New("no usage readout")
		}
		if strings.Contains(text, "not eligible") {
			return nil, "", errors.New("this Google account is not eligible for Antigravity; verify it in a browser")
		}
		if text != "" {
			return nil, "", errors.New(lastLines(text, 2))
		}
		return nil, "", err
	}
	if account == "" {
		return run()
	}
	if m.agyActive(ctx) == account {
		return run()
	}
	if env, hold, err := m.agyAccountEnv(ctx, account); err == nil {
		defer hold()
		p.Env = withEnv(p.Env, env)
		return run()
	} else if errors.Is(err, ErrBadRequest) {
		return nil, "", err
	}
	m.agyMu.Lock()
	defer m.agyMu.Unlock()
	orig := m.agyActive(ctx)
	if orig == account {
		return run()
	}
	if orig == "" {
		return nil, "", errors.New("aisw did not report the active Antigravity profile, so Covey will not switch it")
	}
	m.markAgyRestore(orig)
	if err := m.useAgy(ctx, account); err != nil {
		_ = os.Remove(m.agyRestoreFile())
		return nil, "", err
	}
	defer m.restoreAgy(orig)
	return run()
}

// agyLimits reads Antigravity's usage buckets ("gemini-5h", "3p-weekly", …: remaining_fraction,
// reset_time). A full bucket whose reset time is the epoch or missing has not started yet.
func agyLimits(raw []byte) []Limit {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []Limit
	var walk func(name string, v any)
	walk = func(name string, v any) {
		switch x := v.(type) {
		case map[string]any:
			if f, ok := x["remaining_fraction"].(float64); ok {
				if dis, _ := x["disabled"].(bool); dis {
					return
				}
				label := name
				if id, ok := x["id"].(string); ok && id != "" {
					label = id
				} else if id, ok := x["name"].(string); ok && id != "" && label == "" {
					label = id
				}
				l := Limit{Window: agyWindow(label, x), UsedPercent: max(0, min(100, (1-f)*100))}
				if r, ok := x["reset_time"].(string); ok {
					if t, err := time.Parse(time.RFC3339, r); err == nil && t.Unix() > 0 {
						l.ResetsAt = t.Unix()
					}
				}
				if l.ResetsAt == 0 {
					if s, ok := x["reset_in_seconds"].(float64); ok && s > 0 {
						l.ResetsAt = time.Now().Unix() + int64(s)
					}
				}
				if f >= 1 && l.ResetsAt > 0 && l.ResetsAt-time.Now().Unix() >= 5*3600-120 && strings.Contains(l.Window, "5h") {
					l.ResetsAt = 0 // a rolling "now + 5 hours": the window has not started
				}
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

func agyWindow(label string, x map[string]any) string {
	l := strings.ToLower(label)
	w := ""
	if s, ok := x["window"].(string); ok {
		w = strings.ToLower(s)
	}
	period := label
	switch {
	case strings.Contains(l, "5h") || strings.Contains(w, "5h") || strings.Contains(w, "5 hour"):
		period = "5h"
	case strings.Contains(l, "week") || strings.Contains(w, "week"):
		period = "week"
	}
	group := ""
	if i := strings.IndexByte(l, '-'); i > 0 {
		group = l[:i]
	}
	switch group {
	case "gemini":
		return period + " · Gemini"
	case "3p":
		return period + " · other models"
	case "argon":
		return period + " · Argon"
	case "":
		return period
	}
	return period + " · " + group
}

// withEnv returns base with extra added, without changing base.
func withEnv(base, extra map[string]string) map[string]string {
	env := map[string]string{}
	for k, v := range base {
		env[k] = v
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}
