// Agent accounts: each agent's default sign-in plus the ones Covey holds (signins.go), extra logins (logins.go) and sign-ins borrowed from paired devices (lend.go), their usage limits, and the device's agent-chat settings (warm-up, refill alerts, failover order).
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Account is one sign-in of an agent: one Covey holds, an extra login, a borrowed one, or the
// agent's own default sign-in.
type Account struct {
	Provider string `json:"provider"`
	Account  string `json:"account"` // the sign-in's name; empty is the default sign-in
	Name     string `json:"name"`    // for display: "Codex · gem"
	Active   bool   `json:"active"`  // the sign-in new terminals use
	// Warmup is whether Covey starts this account's 5-hour window as soon as it is free.
	Warmup    bool   `json:"warmup"`
	CanWarmup bool   `json:"can_warmup"`
	HubWarmup bool   `json:"hub_warmup,omitempty"` // Hub coordinates 5-hour warm-up across all seats of this profile
	WarmupBy  string `json:"warmup_by,omitempty"`  // device that last warmed this profile
	Alerts    bool   `json:"alerts"`               // notify when a 5-hour or weekly window is full again
	// NoMoreSeats: the owner said this profile gets no more seats (its plan allows no more
	// sign-ins), so the Agents tab offers no "+ Seat" for it.
	NoMoreSeats bool `json:"no_more_seats,omitempty"`
	// CompactTokens is the profile's auto-compact size here (0: the agent's own).
	CompactTokens int64  `json:"compact_tokens,omitempty"`
	Quota         *Quota `json:"quota,omitempty"`
	LastWarmup    int64  `json:"last_warmup,omitempty"`   // unix seconds
	WarmupUntil   int64  `json:"warmup_until,omitempty"`  // the window Covey started ends then
	NextCheck     int64  `json:"next_check,omitempty"`    // unix seconds
	WarmupError   string `json:"warmup_error,omitempty"`  // the last warm-up's failure
	Covey         bool   `json:"covey,omitempty"`         // a sign-in Covey holds (it can sign it out)
	CanTerminal   bool   `json:"can_terminal,omitempty"`  // it can be made the terminal's sign-in
	Lendable      bool   `json:"lendable,omitempty"`      // a paired device may borrow it (any signed-in seat)
	LentTo        string `json:"lent_to,omitempty"`       // the device holding it now
	BorrowedFrom  string `json:"borrowed_from,omitempty"` // the device it is borrowed from
	HoldState     string `json:"hold_state,omitempty"`    // pending, borrowed, returning or lent
	Peer          string `json:"peer,omitempty"`          // lender, for retrying a checkout
	SourceAccount string `json:"source_account,omitempty"`
	Assigned      bool   `json:"assigned,omitempty"`   // locally held until another device needs it
	Assignable    bool   `json:"assignable,omitempty"` // the Hub can move an idle seat on request
	InChat        bool   `json:"in_chat,omitempty"`    // an open chat on the owning device uses it: it stays there
	Group         string `json:"group,omitempty"`      // profile workspace (Paid Profiles, Free Profiles, custom…)
	// SeatAccount is the account this sign-in is a seat of (seats share its limits); Seat is
	// its number among Seats seats on this device; SeatID names it across devices (seats.go).
	SeatAccount string `json:"seat_account,omitempty"`
	Seat        int    `json:"seat,omitempty"`
	Seats       int    `json:"seats,omitempty"`
	SeatID      string `json:"seat_id,omitempty"`
	// SignedOut is set for a device's own default sign-in that holds no credentials at all: it
	// stays listed so it can be signed in, but it is no seat (never counted or numbered).
	SignedOut bool `json:"signed_out,omitempty"`
	// Empty marks that default sign-in when it holds no credentials at all (not one that
	// expired): the app hides it and offers Add profile instead (owner, 2026-12-17).
	Empty bool `json:"empty,omitempty"`
	// Seatless is a sign-in that is an API key or token plan (Qwen's OpenAI-compatible
	// endpoint): its limits cannot be read and it cannot move, so it is no seat.
	Seatless bool `json:"seatless,omitempty"`
	tokenExpiry
}

// AccountPrefs are the owner's choices for one account.
type AccountPrefs struct {
	Warmup *bool `json:"warmup,omitempty"`
	Alerts *bool `json:"alerts,omitempty"`
	// MoreSeats false hides "+ Seat" for this profile (missing: more seats can be added).
	MoreSeats *bool  `json:"more_seats,omitempty"`
	Group     string `json:"group,omitempty"` // explicit profile workspace override
}

// Target is one step of the failover order.
type Target struct {
	Provider string `json:"provider"`
	Account  string `json:"account,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Continue bool   `json:"continue,omitempty"`
}

// DefaultWorkspaces are the workspaces of a new device; the owner names the others.
var DefaultWorkspaces = []string{"Personal"}

// DefaultProfileGroups are the initial profile workspaces that keep agent sign-ins organized.
var DefaultProfileGroups = []string{"Paid Profiles", "Free Profiles"}

// Settings are this device's agent-chat settings.
type Settings struct {
	Accounts map[string]AccountPrefs `json:"accounts,omitempty"` // key provider/account
	// Workspaces are the owner's named chat workspaces (default: Personal).
	Workspaces []string `json:"workspaces,omitempty"`
	// ProfileGroups are the owner's named profile workspaces (default: Paid Profiles, Free Profiles).
	ProfileGroups []string `json:"profile_groups,omitempty"`
	// PinnedFolders are project folder paths the owner pinned near the top of the Agents list.
	PinnedFolders []string `json:"pinned_folders,omitempty"`
	// WorkspaceRoots are folders the owner added beside ~/@Projects (relative to home, such as
	// @Teresol); each holds projects and @-workspaces like ~/@Projects does.
	WorkspaceRoots []string `json:"workspace_roots,omitempty"`
	// Failover is the order work moves through when a chat's account hits a usage limit.
	// Empty means: the same agent's other accounts, then the other agents.
	Failover []Target `json:"failover,omitempty"`
	// Interaction is the device's mode for chats and agents: attended, unattended or empty
	// (a legacy ~/.agent-mode not imported yet, else unattended).
	Interaction string `json:"interaction,omitempty"`
	// OperatorScopes is what agents in chats this device operates on other devices may use
	// here (internal/opgrant: browser, ports, dev); nil means the defaults, empty means none.
	// OperatorHours is how long a grant lasts after the last message (0: 12 hours).
	OperatorScopes *[]string `json:"operator_scopes,omitempty"`
	OperatorHours  int       `json:"operator_hours,omitempty"`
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
	// Borrow are sign-ins this device borrows from paired devices.
	Borrow []Borrow `json:"borrow,omitempty"`
	// Loop holds the loop settings new chats start with.
	Loop LoopDefaults `json:"loop,omitempty"`
	// Role is "" for an ordinary device or RoleServer for a server agent (no UI, may relay).
	Role string `json:"role,omitempty"`
	// Hub is the device ID of the Hub that owns and lends the owner's seats ("" : none, every
	// device lends its own); HubBackup takes over while the Hub is down (seat_hub.go).
	Hub       string `json:"hub,omitempty"`
	HubBackup string `json:"hub_backup,omitempty"`
	// ServerSync chooses which items auto-sync with the Covey Server (server_sync.go).
	ServerSync ServerSyncConfig `json:"server_sync,omitempty"`
	// StuckAfter is how many times the same failure comes back before a chat is marked stuck
	// (nil: DefaultStuckAfter, 0: off); StuckNote also tells the working agent (stuck.go).
	StuckAfter *int `json:"stuck_after,omitempty"`
	StuckNote  bool `json:"stuck_note,omitempty"`
	// CompactTokens is the auto-compact size of every chat on a profile, by agent and profile
	// name ("claude/gymfi"); see compactlimit.go.
	CompactTokens map[string]int64 `json:"compact_tokens,omitempty"`
}

// LoopDefaults are the loop and retry settings new chats start with.
type LoopDefaults struct {
	Prompt     string `json:"prompt,omitempty"`
	Alert      string `json:"alert,omitempty"`
	RetryLimit *int   `json:"retry_limit,omitempty"`
	RetryAlert string `json:"retry_alert,omitempty"`
}

// WarmupsEnabled reports the global warm-up switch (default on, except on Android).
// warmable reports the agents Covey can send a warm-up ping. The keeper still pings only a
// 5-hour window the sign-in reports and nobody started, so a Claude plan with only a weekly
// window is never pinged.
func warmable(provider string) bool {
	return provider == "codex" || provider == "claude" || provider == "agy"
}

// WarmupsEnabled is the global warm-up switch (a server agent never warms up: hub_custody.go).
func (s Settings) WarmupsEnabled() bool {
	return boolOr(s.Warmups, runtime.GOOS != "android")
}

// accountWarmupDefault is an account's warm-up switch until the owner sets it: on for
// computers, off on Android (battery) and on a server agent, which runs no agent program.
func (s Settings) accountWarmupDefault() bool {
	return runtime.GOOS != "android" && !s.ServerAgent()
}

// SmokeEnabled reports whether protocol checks run after CLI updates.
func (s Settings) SmokeEnabled() bool {
	return boolOr(s.SmokeChecks, runtime.GOOS != "android")
}

func accountKey(provider, account string) string { return provider + "/" + account }

func (m *Manager) settingsFile() string { return filepath.Join(m.State, "agentchat", "settings.json") }

// Workspaces returns the device's configured chat workspaces (defaulting to DefaultWorkspaces).
func (m *Manager) Workspaces() []string {
	ws := normalizeWorkspaces(m.Settings().Workspaces)
	if len(ws) == 0 {
		return slices.Clone(DefaultWorkspaces)
	}
	return ws
}

// keepUsedWorkspaces saves the names this device's chats are in while none are saved: earlier
// versions offered more names by default, and new chats must keep going where the old ones are.
func (m *Manager) keepUsedWorkspaces() {
	if len(normalizeWorkspaces(m.Settings().Workspaces)) > 0 {
		return
	}
	var used []string
	for _, s := range m.sessions {
		if s.info.Workspace != "" {
			used = append(used, s.info.Workspace)
		}
	}
	slices.Sort(used)
	if names := normalizeWorkspaces(append(slices.Clone(DefaultWorkspaces), used...)); len(names) > len(DefaultWorkspaces) {
		_, _ = m.SaveWorkspaces(names)
	}
}

// SaveWorkspaces persists the device's chat workspaces list.
func (m *Manager) SaveWorkspaces(list []string) ([]string, error) {
	ws := normalizeWorkspaces(list)
	if len(ws) == 0 {
		ws = slices.Clone(DefaultWorkspaces)
	}
	s := m.Settings()
	s.Workspaces = ws
	if err := m.SaveSettings(s); err != nil {
		return nil, err
	}
	return ws, nil
}

// EnsureWorkspace adds name to Settings.Workspaces when not already present.
func (m *Manager) EnsureWorkspace(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	cur := m.Workspaces()
	for _, w := range cur {
		if strings.EqualFold(w, name) {
			return
		}
	}
	_, _ = m.SaveWorkspaces(append(cur, name))
}

func normalizeWorkspaces(list []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range list {
		w := strings.TrimSpace(raw)
		if w == "" || len(w) > 40 {
			continue
		}
		k := strings.ToLower(w)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, w)
	}
	return out
}

// InferWorkspace picks the matching workspace for a project folder, defaulting to Personal.
func InferWorkspace(cwd string, workspaces []string) string {
	if len(workspaces) == 0 {
		workspaces = DefaultWorkspaces
	}
	low := strings.ToLower(filepath.ToSlash(cwd))
	parts := strings.Split(low, "/")
	for _, w := range workspaces {
		wl := strings.ToLower(w)
		if wl == "personal" {
			continue
		}
		for _, p := range parts {
			if p == wl || strings.Contains(p, wl) {
				return w
			}
		}
	}
	for _, w := range workspaces {
		if strings.EqualFold(w, "Personal") {
			return w
		}
	}
	return workspaces[0]
}

// ProfileGroups returns the device's configured profile workspaces (defaulting to DefaultProfileGroups).
func (m *Manager) ProfileGroups() []string {
	if m.assignmentHub() {
		m.seatHub.pmu.Lock()
		gs := m.loadHubProfiles().Groups
		m.seatHub.pmu.Unlock()
		return gs
	}
	return cleanProfileGroups(m.Settings().ProfileGroups)
}

// SaveProfileGroups persists the device's profile workspaces list (and updates the Hub).
func (m *Manager) SaveProfileGroups(list []string) ([]string, error) {
	gs := cleanProfileGroups(list)
	if m.assignmentHub() {
		st, err := m.saveHubProfileUpdate(HubProfileUpdate{Groups: gs})
		if err != nil {
			return nil, err
		}
		return st.Groups, nil
	}
	s := m.Settings()
	s.ProfileGroups = gs
	if err := m.SaveSettings(s); err != nil {
		return nil, err
	}
	if m.onHubPolicy() {
		go m.pushHubProfile(context.Background(), HubProfileUpdate{Groups: gs})
	}
	return gs, nil
}

// SetAccountGroup assigns a profile workspace to provider/account (empty clears the override so
// automatic grouping applies), adds custom group names to ProfileGroups, and syncs to the Hub
// so every seat of that profile shares the same group across all linked devices.
func (m *Manager) SetAccountGroup(provider, account, group string) (string, []string, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return "", nil, fmt.Errorf("%w: provider is required", ErrBadRequest)
	}
	group = strings.TrimSpace(group)
	if strings.EqualFold(group, "Borrowed Profiles") {
		group = ""
	}
	if len(group) > 40 {
		return "", nil, fmt.Errorf("%w: group name is too long", ErrBadRequest)
	}
	meta := m.seatMetas()[leaseKey(provider, account)]
	profileAccount := firstNonEmpty(meta.Account, account)
	if m.assignmentHub() {
		g := group
		st, err := m.saveHubProfileUpdate(HubProfileUpdate{Provider: provider, Account: profileAccount, Group: &g})
		if err != nil {
			return "", nil, err
		}
		return st.Profiles[profileKey(provider, profileAccount)].Group, st.Groups, nil
	}
	s := m.Settings()
	if s.Accounts == nil {
		s.Accounts = map[string]AccountPrefs{}
	}
	key := accountKey(provider, account)
	pref := s.Accounts[key]
	pref.Group = group
	s.Accounts[key] = pref
	gs := cleanProfileGroups(s.ProfileGroups)
	if group != "" {
		found := false
		for _, g := range gs {
			if strings.EqualFold(g, group) {
				group = g
				pref.Group = g
				s.Accounts[key] = pref
				found = true
				break
			}
		}
		if !found {
			gs = append(gs, group)
		}
		s.ProfileGroups = gs
	}
	if err := m.SaveSettings(s); err != nil {
		return "", nil, err
	}
	if m.onHubPolicy() {
		g := group
		go m.pushHubProfile(context.Background(), HubProfileUpdate{Provider: provider, Account: profileAccount, Group: &g})
	}
	return group, m.ProfileGroups(), nil
}

// InferProfileGroup picks the default profile workspace for an account with no explicit group.
func InferProfileGroup(provider, plan, borrowedFrom, holdState string, groups []string) string {
	groups = cleanProfileGroups(groups)
	pick := func(want string) string {
		for _, g := range groups {
			if strings.EqualFold(g, want) {
				return g
			}
		}
		return want
	}
	p := strings.ToLower(strings.TrimSpace(plan))
	if p == "free" {
		return pick("Free Profiles")
	}
	if p != "" {
		return pick("Paid Profiles")
	}
	if loginFamily(provider) == "claude" {
		return pick("Paid Profiles")
	}
	return pick("Free Profiles")
}

func (m *Manager) cachedQuotaPlan(provider, account string) string {
	if m.custodyOnly() {
		return m.custodyPlan(provider, account)
	}
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	if q, ok := m.quotas[accountKey(provider, account)]; ok && q.Plan != "" {
		return q.Plan
	}
	if account == "" {
		if q, ok := m.quotas[provider]; ok && q.Plan != "" {
			return q.Plan
		}
	}
	return ""
}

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
	if err := checkOperatorScopes(s.OperatorScopes, s.OperatorHours); err != nil {
		return err
	}
	switch s.Role {
	case "", RoleServer:
	case roleServerAlias:
		s.Role = RoleServer
	default:
		return fmt.Errorf("%w: role is empty (a device) or %q (a server agent)", ErrBadRequest, roleServerAlias)
	}
	if s.StuckAfter != nil && (*s.StuckAfter < 0 || *s.StuckAfter > 20) {
		return fmt.Errorf("%w: stuck_after is 0 (off) to 20", ErrBadRequest)
	}
	for _, n := range s.CompactTokens {
		if err := checkCompactTokens(n, false); err != nil {
			return err
		}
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
func (m *Manager) Accounts(refresh bool) []Account { return m.accounts(quotaAge(refresh)) }

// accounts lists the accounts with limits no older than maxAge.
func (m *Manager) accounts(maxAge time.Duration) []Account {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	set := m.Settings()
	groups := m.ProfileGroups()
	out := m.accountList(ctx)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := m.accountQuotaAge(ctx, out[i].Provider, out[i].Account, maxAge)
			if out[i].SignedOut && out[i].Account == "" {
				// Nothing is signed in on this device: say so instead of the CLI's own wording.
				q.Error = "not signed in to " + out[i].Name + " here: sign in to add a seat"
			}
			q.SignIn = signInError(q.Error) && m.canSignInAgain(out[i])
			explicit := strings.TrimSpace(set.Accounts[accountKey(out[i].Provider, out[i].Account)].Group)
			if m.assignmentHub() || (out[i].Assigned && m.onHubPolicy()) {
				if hp, ok := m.cachedHubProfile(out[i].Provider, out[i].SeatAccount); ok && hp.Group != "" {
					explicit = hp.Group
				}
			}
			if explicit != "" && !strings.EqualFold(explicit, "Borrowed Profiles") {
				out[i].Group = explicit
			} else {
				out[i].Group = InferProfileGroup(out[i].Provider, q.Plan, out[i].BorrowedFrom, out[i].HoldState, groups)
			}
			q.Group = out[i].Group
			q.BorrowedFrom = out[i].BorrowedFrom
			q.LentTo = out[i].LentTo
			q.HoldState = out[i].HoldState
			out[i].Quota = &q
		}()
	}
	wg.Wait()
	signedInSeats(out)
	return out
}

// signedInSeats renumbers seats once limits are read: a seat is a signed-in sign-in (owner,
// 2026-12-16), so a signed-out one gets no number (Seat 0) and is not counted in Seats.
func signedInSeats(out []Account) {
	groups := map[string][]int{}
	for i := range out {
		k := loginFamily(out[i].Provider) + "/" + strings.ToLower(out[i].SeatAccount)
		groups[k] = append(groups[k], i)
	}
	for _, idx := range groups {
		slices.SortStableFunc(idx, func(a, b int) int { return out[a].Seat - out[b].Seat })
		n := 0
		for _, i := range idx {
			if q := out[i].Quota; out[i].SignedOut || q != nil && signInError(q.Error) {
				out[i].SignedOut = true // the app shows "Signed out", never "#1"
				out[i].Seat = 0
				continue
			}
			if out[i].Seatless {
				out[i].Seat = 0
				continue
			}
			n++
			out[i].Seat = n
		}
		for _, i := range idx {
			out[i].Seats = n
		}
	}
}

// canSignInAgain reports whether Covey can sign a in anew: a sign-in Covey holds, or the
// device's own Claude Code, Codex or Qwen Code sign-in (Antigravity's own lives in the system
// keyring, and a Qwen Code that runs on an API key has none).
func (m *Manager) canSignInAgain(a Account) bool {
	if a.BorrowedFrom != "" || a.LentTo != "" {
		return false
	}
	if a.Account == "" {
		return a.Provider == "claude" || a.Provider == "codex" || a.Provider == "qwen" && !a.Seatless
	}
	return a.Covey
}

// accountList lists the accounts with the owner's settings, without reading limits.
func (m *Manager) accountList(ctx context.Context) []Account {
	set := m.Settings()
	groups := m.ProfileGroups()
	st := m.keeperState()
	term := m.terminalChoice()
	moves := m.pendingMoves()
	custody := set.ServerAgent() // it keeps seats and runs no agent program (hub_custody.go)
	var out []Account
	for _, ps := range m.Providers() {
		p := ps.Provider
		if p.ID == "claude-acp" {
			continue // runs Claude Code's sign-ins, listed under Claude
		}
		held := m.heldBorrows(p.ID)
		covey := m.coveySignins(p.ID)
		// A seat is listed with or without the agent's program: a Server Agent has none.
		if !ps.Available && len(held) == 0 && !(custody && len(covey) > 0) {
			continue
		}
		names := []string{""}
		names = append(names, covey...)
		for _, l := range m.logins(set) {
			if l.Provider == p.ID && !slices.Contains(names, l.Name) {
				names = append(names, l.Name)
			}
		}
		for key, lease := range m.leases() {
			if family, name, ok := strings.Cut(key, "/"); ok && family == p.ID && lease.Persistent &&
				name != defaultLoanProfile && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		borrowedFrom := map[string]string{}
		for _, b := range set.Borrow {
			if b.Provider == p.ID && !slices.Contains(names, b.Local) {
				names = append(names, b.Local)
				borrowedFrom[b.Local] = firstNonEmpty(b.PeerName, b.Peer)
			}
		}
		heldByName := map[string]heldBorrow{}
		for _, b := range held {
			if !slices.Contains(names, b.Local) {
				names = append(names, b.Local)
				borrowedFrom[b.Local] = firstNonEmpty(b.PeerName, b.Peer)
			}
			heldByName[b.Local] = b
		}
		// The default sign-in is left out when it repeats a listed one or holds none; a Server
		// Agent has none of its own, only seats.
		if custody {
			names = names[1:]
			if len(names) == 0 {
				continue
			}
		} else if m.lentTo(p.ID, "") == "" && m.hideDefault(p.ID, names[1:]) {
			if same := m.defaultSignin(p.ID).same; same != "" && term[loginFamily(p.ID)] == "" && p.ID != "agy" {
				term[loginFamily(p.ID)] = same // the terminal runs that account
			}
			names = names[1:]
		}
		if p.ID != "qwen" && p.Protocol != ProtoClaude && p.Protocol != ProtoCodex && len(p.Usage) == 0 && len(names) <= 1 && (len(names) == 0 || names[0] == "") {
			// An agent without usage limits or accounts: nothing to show.
			continue
		}
		for _, n := range names {
			a := Account{Provider: p.ID, Account: n, Name: p.Name, Covey: slices.Contains(covey, n),
				CanWarmup: warmable(p.ID) && borrowedFrom[n] == "", BorrowedFrom: borrowedFrom[n]}
			a.SignedOut = n == "" && m.defaultSignin(p.ID).signedOut
			a.Empty = a.SignedOut
			a.Seatless = n == "" && p.ID == "qwen" && !a.SignedOut && qwenLoanFile(m.defaultLoanDir("qwen")) == ""
			a.Active = term[loginFamily(p.ID)] == n && (n != "" || p.ID != "agy")
			a.CanTerminal = a.Covey || (n == "" && p.ID != "agy")
			if m.canOfferLoan(p.ID, n) || a.Covey && slices.Contains(signinAgents, p.ID) {
				a.Lendable = m.mayLend() && !m.signedOut(p.ID, n) // every signed-in seat of the Hub (no lend switch)
				a.Assignable = a.Lendable && m.assignsSeats(p.ID)
				a.LentTo = m.lentTo(p.ID, n)
				if m.leases()[leaseKey(p.ID, n)].Persistent {
					a.HoldState = "lent"
					lease := m.leases()[leaseKey(p.ID, n)]
					_, parked := ownerLoanPaths(p.ID, firstNonEmpty(lease.OwnerDir, m.loanDir(p.ID, n)), lease.Credential)
					a.tokenExpiry = m.recoveryExpiry(p.ID, parked)
				} else if custody {
					cred, _, _ := m.seatPaths(p.ID, n)
					a.tokenExpiry = m.recoveryExpiry(p.ID, cred)
				}
				if a.LentTo != "" {
					a.CanWarmup, a.CanTerminal = false, false
					a.InChat = a.Assignable && m.seatInChat(p.ID, n)
				}
			}
			if b, ok := heldByName[n]; ok {
				a.Name += " · " + borrowLabel(b.Name)
				if !b.Assigned {
					a.Name = p.Name + " · Borrower · " + borrowLabel(b.Name)
				}
				a.Peer, a.SourceAccount = b.Peer, b.Name
				a.Assigned = b.Assigned
				dir := m.heldBorrowDir(b)
				switch {
				case fileExists(filepath.Join(dir, returningSignin)):
					a.HoldState = "returning"
					a.tokenExpiry = m.signinExpiry(p.ID, dir, returningSignin)
				case b.Ready && fileExists(filepath.Join(dir, b.credential())):
					a.HoldState = "borrowed"
					a.CanTerminal = ps.Available && p.ID != "agy"
					a.CanWarmup = ps.Available && warmable(p.ID)
					a.tokenExpiry = m.signinExpiry(p.ID, dir, b.credential())
				default:
					a.HoldState = "pending"
				}
			} else if n != "" {
				a.Name += " · " + n
			}
			if mv, ok := moves[leaseKey(p.ID, n)]; ok && n != "" {
				a.HoldState, a.LentTo = "moving", firstNonEmpty(mv.ToName, mv.To)
				a.CanWarmup, a.CanTerminal, a.Lendable = false, false, false
			}
			if custody {
				a.CanWarmup, a.CanTerminal, a.Active = false, false, false
			}
			pref := set.Accounts[accountKey(p.ID, n)]
			a.Warmup = a.CanWarmup && boolOr(pref.Warmup, set.accountWarmupDefault())
			// Refill notices are opt-in (owner, 2026-12-13): warm-ups restart windows silently.
			a.Alerts = boolOr(pref.Alerts, false)
			a.NoMoreSeats = !boolOr(pref.MoreSeats, true)
			a.CompactTokens = set.CompactTokens[compactProfileKey(a.Provider, m.profileLabel(a.Provider, a.Account))]
			explicitGroup := strings.TrimSpace(pref.Group)
			if custody && m.assignmentHub() {
				label := seatLabel(a, m.seatMetas()[leaseKey(p.ID, n)])
				hp := m.hubProfileOf(p.ID, label)
				if hp.Group != "" {
					explicitGroup = hp.Group
				}
				a.HubWarmup = warmable(p.ID) && boolOr(hp.Warmup, true)
				a.LastWarmup = max(a.LastWarmup, hp.LastWarmup)
				a.WarmupBy = hp.WarmupBy
				if hp.WarmupError != "" {
					a.WarmupError = hp.WarmupError
				}
				if _, receipts, err := m.hubWarmups(p.ID, n); err == nil {
					for _, until := range receipts {
						a.WarmupUntil = max(a.WarmupUntil, until)
					}
				}
			} else if !custody && a.Assigned && m.onHubPolicy() {
				label := seatLabel(a, m.seatMetas()[leaseKey(p.ID, n)])
				if hp, ok := m.cachedHubProfile(p.ID, label); ok {
					if hp.Group != "" {
						explicitGroup = hp.Group
					}
					a.HubWarmup = warmable(p.ID) && boolOr(hp.Warmup, true)
					a.LastWarmup = max(a.LastWarmup, hp.LastWarmup)
					if hp.WarmupBy != "" {
						a.WarmupBy = hp.WarmupBy
					}
					if hp.WarmupError != "" && a.WarmupError == "" {
						a.WarmupError = hp.WarmupError
					}
				} else if warmable(p.ID) {
					a.HubWarmup = boolOr(pref.Warmup, true)
				}
			}
			if explicitGroup != "" && !strings.EqualFold(explicitGroup, "Borrowed Profiles") {
				a.Group = explicitGroup
			} else {
				from, hold := a.BorrowedFrom, a.HoldState
				if a.Assigned && hold == "borrowed" {
					from, hold = "", ""
				}
				a.Group = InferProfileGroup(p.ID, m.cachedQuotaPlan(p.ID, n), from, hold, groups)
			}
			if ks := st[accountKey(p.ID, n)]; ks != nil {
				a.LastWarmup, a.WarmupError, a.NextCheck = ks.Warmed, warmupErrorLine(ks.WarmupError), ks.NextCheck
				for _, until := range ks.Receipts {
					a.WarmupUntil = max(a.WarmupUntil, until)
				}
			}
			out = append(out, a)
		}
	}
	m.numberSeats(out)
	return out
}

func boolOr(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

// accountQuota reads (or reuses) one account's limits; refresh wants a readout under
// quotaFresh old.
func (m *Manager) accountQuota(ctx context.Context, provider, account string, refresh bool) Quota {
	return m.accountQuotaAge(ctx, provider, account, quotaAge(refresh))
}

func (m *Manager) accountQuotaAge(ctx context.Context, provider, account string, maxAge time.Duration) Quota {
	if m.custodyOnly() {
		// A Server Agent reads nothing: it serves the last reading a borrower reported.
		return m.custodyQuota(provider, account)
	}
	return m.cachedQuota(accountKey(provider, account), maxAge, func() Quota {
		p, err := m.provider(provider)
		if err != nil {
			return Quota{Provider: provider, Account: account, Error: err.Error(), Updated: time.Now().Unix()}
		}
		q, ok := m.liveQuota(ctx, p, account)
		if !ok {
			q = m.readAccountQuota(ctx, p, account)
		}
		if b := m.heldBorrow(provider, account); b != nil && b.Ready && m.PeerJSON != nil {
			hb := *b
			if q.Error == "" {
				go func() {
					c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					m.syncHeldSeat(c, hb)
					_ = m.reportHeldQuota(c, hb, false)
				}()
			}
		}
		return q
	})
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
		if err = m.checkNotLent(p.ID, ""); err != nil {
			break
		}
		if p.ID == "agy" {
			q.Limits, q.Text, err = m.agyQuota(ctx, p, account)
			break
		}
		if p.ID == "qwen" {
			break
		}
		ap, _, prepErr := m.prepareAccount(ctx, p, "")
		if prepErr != nil {
			err = prepErr
			break
		}
		defer ap.finish()
		return m.readQuota(ctx, ap)
	case m.heldBorrow(p.ID, account) == nil && m.borrowed(p.ID, account) != nil:
		err = errors.New("borrowed: its limits show on the device that lends it")
	case m.login(p.ID, account) != nil && len(m.login(p.ID, account).Usage) > 0:
		q.Limits, err = m.loginUsage(ctx, *m.login(p.ID, account))
	case m.lentTo(p.ID, account) != "":
		err = fmt.Errorf("lent to %s", m.lentTo(p.ID, account))
	case p.ID == "qwen":
		// Qwen exposes different quota schemes across its account types.
		// No verified five-hour reset is available from this CLI integration.
	case m.login(p.ID, account) != nil || ((m.isCoveySignin(p.ID, account) || m.heldBorrow(p.ID, account) != nil) && p.ID != "agy" && p.Protocol != ProtoCodex):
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
		err = fmt.Errorf("Covey cannot read %s limits for sign-in %q", p.Name, account)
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
// call once the agent has started. Covey's sign-ins run with their own credentials folder (or,
// for Antigravity, a private keyring) beside the device's shared configuration.
func (m *Manager) prepareAccount(ctx context.Context, p Provider, account string) (Provider, func(), error) {
	noop := func() {}
	if account == "" {
		if slices.Contains(loanProviders, loginFamily(p.ID)) && p.ID != "agy" {
			m.lendMu.Lock()
			lease := m.leases()[leaseKey(p.ID, "")]
			if lease.active() {
				m.lendMu.Unlock()
				return p, noop, fmt.Errorf("%w: the default profile is lent to %s", ErrBusy, firstNonEmpty(lease.HolderName, lease.Holder))
			}
			if fileExists(filepath.Join(m.defaultLoanDir(p.ID), parkedSignin)) {
				m.lendMu.Unlock()
				return p, noop, fmt.Errorf("%w: the sign-in is checked out under another profile", ErrBusy)
			}
			p.hold = m.pinSigninLocked(m.defaultLoanDir(p.ID))
			m.lendMu.Unlock()
		}
		return p, noop, nil
	}
	if b := m.heldBorrow(p.ID, account); b != nil {
		return m.prepareHeldBorrow(ctx, p, *b)
	}
	if err := m.checkNotLent(p.ID, account); err != nil {
		return p, noop, err
	}
	if l := m.login(p.ID, account); l != nil {
		if l.ConfigDir != "" && len(l.Command) == 0 && slices.Contains(loanProviders, loginFamily(p.ID)) {
			m.lendMu.Lock()
			lease := m.leases()[leaseKey(p.ID, account)]
			if lease.active() || fileExists(filepath.Join(m.loanDir(p.ID, account), parkedSignin)) {
				m.lendMu.Unlock()
				return p, noop, fmt.Errorf("%w: the sign-in is lent", ErrBusy)
			}
			p.hold = m.pinSigninLocked(m.loanDir(p.ID, account))
			m.lendMu.Unlock()
		}
		return m.applyLogin(p, *l), noop, nil
	}
	if b := m.borrowed(p.ID, account); b != nil {
		env, err := m.borrowEnv(ctx, *b)
		if err != nil {
			return p, noop, err
		}
		return m.withSigninEnv(p, env), noop, nil
	}
	if !m.isCoveySignin(p.ID, account) {
		return p, noop, fmt.Errorf("%w: %s has no sign-in %q on this device", ErrBadRequest, p.Name, account)
	}
	m.lendMu.Lock()
	lease := m.leases()[leaseKey(p.ID, account)]
	if lease.active() {
		m.lendMu.Unlock()
		return p, noop, fmt.Errorf("%w: %s is lent to %s", ErrBusy, account, firstNonEmpty(lease.HolderName, lease.Holder))
	}
	pin := m.pinSigninLocked(m.loanDir(p.ID, account))
	p.hold = pin
	m.lendMu.Unlock()
	if p.ID == "agy" {
		env, hold, err := m.agyAccountEnv(ctx, account)
		if err != nil {
			pin()
			return p, noop, err
		}
		p.Env = withEnv(p.Env, env)
		p.hold = func() { hold(); pin() }
		return p, noop, nil
	}
	env, err := m.signinEnv(p.ID, account)
	if err != nil {
		p.finish()
		return p, noop, err
	}
	return m.withSigninEnv(p, env), noop, nil
}

// withSigninEnv adds a sign-in's environment to p, including the command that continues the
// chat in a terminal.
func (m *Manager) withSigninEnv(p Provider, env map[string]string) Provider {
	p.Env = withEnv(p.Env, env)
	if len(p.Terminal) > 0 {
		term := []string{"env"}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			term = append(term, k+"="+env[k])
		}
		p.Terminal = append(term, p.Terminal...)
	}
	return p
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

// agyQuota reads `agy usage --json` for an account (through its private keyring).
func (m *Manager) agyQuota(ctx context.Context, p Provider, account string) ([]Limit, string, error) {
	if account == "" {
		return m.agyUsage(ctx, p, false) // the desktop's own sign-in may live in its home
	}
	prepared, release, err := m.prepareAccount(ctx, p, account)
	if err != nil {
		return nil, "", err
	}
	release()
	defer prepared.finish()
	return m.agyUsage(ctx, prepared, m.login(p.ID, account) == nil) // a wrapper may need the home
}

// agyUsage runs `agy usage --json`, with small first from agyUsageHome.
func (m *Manager) agyUsage(ctx context.Context, p Provider, small bool) ([]Limit, string, error) {
	run := func(env map[string]string, dir string) ([]Limit, string, error) {
		cmd, err := m.Launcher.command(ctx, Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: env}, dir, "usage", "--json")
		if err != nil {
			return nil, "", err
		}
		b, err := cmd.CombinedOutput()
		text := agyNoise(strings.TrimSpace(ansiRE.ReplaceAllString(string(b), "")))
		if i := strings.IndexByte(text, '{'); i >= 0 {
			if limits := agyLimits([]byte(text[i:])); len(limits) > 0 {
				return limits, "", nil
			}
		}
		if err == nil {
			err = errors.New("no usage readout")
		}
		if strings.Contains(text, "Please sign in") {
			return nil, "", errors.New("not signed in to Antigravity here: sign in from Accounts & limits")
		}
		if strings.Contains(text, "not eligible") {
			return nil, "", errors.New("this Google account is not eligible for Antigravity; verify it in a browser")
		}
		if text != "" {
			return nil, "", errors.New(lastLines(text, 2))
		}
		return nil, "", err
	}
	if !small {
		return run(p.Env, m.home())
	}
	if home, err := m.agyUsageHome(); err == nil {
		if limits, text, err := run(withEnv(p.Env, map[string]string{"HOME": home}), home); err == nil {
			m.agyFullReads.Store(false)
			return limits, text, nil
		}
	}
	limits, text, err := run(p.Env, m.home())
	if err == nil {
		m.agyFullReads.Store(true)
	}
	return limits, text, err
}

// agyLogRE matches Antigravity's Go log lines ("I1211 11:25:12.904890 1 file.go:66] …"),
// including the "logging before google.Init" ones, which are noise in a usage readout.
var agyLogRE = regexp.MustCompile(`^(ERROR: logging before google\.Init: )?[IWEF]\d{4} \d\d:\d\d:\d\d\.\d+ +\d+ [^ ]+:\d+\] `)

// agyNoise drops Antigravity's log lines from its output.
func agyNoise(text string) string {
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		if !agyLogRE.MatchString(strings.TrimSpace(line)) {
			keep = append(keep, line)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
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
				if f >= 1 && l.ResetsAt > 0 && l.ResetsAt-time.Now().Unix() >= 5*3600-rollingSlack && strings.Contains(l.Window, "5h") {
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
