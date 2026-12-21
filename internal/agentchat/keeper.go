// Limit keeper: watches each agent account's 5-hour and weekly windows, starts a free 5-hour window with one tiny low-effort prompt so its reset clock runs, and tells the owner when a window is full again.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Notice is something Covey tells the owner outside a chat's turn: a refilled limit, a paused
// loop, a failover, a warm-up.
type Notice struct {
	Kind  string // refill, loop, failover, warmup
	Title string
	Body  string
	Chat  *Info // the chat it is about, if any
	Here  bool  // the owner is using Covey on this device
	// Urgent asks for the owner at once: the alert tone repeats until the notification is seen.
	Urgent bool
}

// Notice kinds.
const (
	NoticeRefill   = "refill"
	NoticeLoop     = "loop"
	NoticeFailover = "failover"
	NoticeWarmup   = "warmup"
)

func (m *Manager) notify(n Notice) {
	if m.OnNotice != nil {
		n.Here = m.here()
		m.OnNotice(n)
	}
}

// keepState is what the keeper remembers per account (STATE/agentchat/keeper.json).
type keepState struct {
	Limits []Limit `json:"limits,omitempty"`
	// Receipts: window → the time until which Covey's warm-up covers it (never ping twice).
	Receipts    map[string]int64 `json:"receipts,omitempty"`
	Warmed      int64            `json:"warmed,omitempty"`
	WarmupError string           `json:"warmup_error,omitempty"`
	NextCheck   int64            `json:"next_check,omitempty"`
}

func (m *Manager) keeperFile() string { return filepath.Join(m.State, "agentchat", "keeper.json") }

func (m *Manager) loadKeeper() {
	m.keepMu.Lock()
	defer m.keepMu.Unlock()
	if m.keep != nil {
		return
	}
	m.keep = map[string]*keepState{}
	if b, err := os.ReadFile(m.keeperFile()); err == nil {
		_ = json.Unmarshal(b, &m.keep)
	}
}

// keeperState returns a copy of the keeper's records.
func (m *Manager) keeperState() map[string]*keepState {
	m.loadKeeper()
	m.keepMu.Lock()
	defer m.keepMu.Unlock()
	out := make(map[string]*keepState, len(m.keep))
	for k, v := range m.keep {
		c := *v
		c.Receipts = maps.Clone(v.Receipts)
		out[k] = &c
	}
	return out
}

func (m *Manager) editKeeper(key string, fn func(*keepState)) {
	m.loadKeeper()
	m.keepMu.Lock()
	ks := m.keep[key]
	if ks == nil {
		ks = &keepState{}
		m.keep[key] = ks
	}
	if ks.Receipts == nil {
		ks.Receipts = map[string]int64{}
	}
	fn(ks)
	b, _ := json.MarshalIndent(m.keep, "", " ")
	_ = os.MkdirAll(filepath.Dir(m.keeperFile()), 0o700)
	_ = writeAtomic(m.keeperFile(), b)
	m.keepMu.Unlock()
}

func (m *Manager) wakeKeeper() {
	select {
	case m.keepWake <- struct{}{}:
	default:
	}
}

// runKeeper checks accounts until ctx ends, waking near each window's reset.
func (m *Manager) runKeeper(ctx context.Context) {
	if m.NoKeeper {
		return
	}
	select {
	case <-time.After(20 * time.Second): // let the agent settle after start
	case <-ctx.Done():
		return
	}
	for {
		m.smokeTick(ctx)
		wait := m.keepTick(ctx)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-m.keepWake:
		case <-t.C:
		}
		t.Stop()
	}
}

// keepTick reads the watched accounts' limits, sends refill alerts and warm-ups, and returns
// how long to wait before the next check.
func (m *Manager) keepTick(ctx context.Context) time.Duration {
	if m.custodyOnly() {
		if m.assignmentHub() {
			// A custody-only assignment Hub never runs provider CLIs itself, but decides which
			// single seat-owning device sends each profile's 5-hour warm-up ping.
			return m.hubWarmupTick(ctx)
		}
		return 30 * time.Minute // a Server Agent reads no limits and sends no warm-up
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	now := time.Now().Unix()
	next := int64(0)
	watched := 0
	warmups := m.Settings().WarmupsEnabled()
	var warm []dueWarmup
	for _, a := range m.accountList(ctx) {
		if !a.Warmup && !a.Alerts {
			continue
		}
		watched++
		key := accountKey(a.Provider, a.Account)
		q := m.accountQuota(ctx, a.Provider, a.Account, true)
		if q.Error != "" || len(q.Limits) == 0 {
			continue
		}
		prev := m.keeperState()[key]
		if a.Alerts && prev != nil {
			m.refillAlerts(a, prev, q.Limits, now)
		}
		m.editKeeper(key, func(ks *keepState) { ks.Limits = q.Limits })
		// When a seat Hub is online, the Hub decides which single device sends the 5-hour
		// warm-up ping for each Hub profile so seats of one profile never race or double-ping.
		if a.Assigned && m.onHubPolicy() && !m.hubDown() {
			continue
		}
		if a.Warmup && a.CanWarmup && warmups && !m.profileWorking(a) {
			var due []string
			for _, l := range q.Limits {
				if !strings.HasPrefix(l.Window, "5h") || windowStarted(l, now) || windowBlocked(l, q.Limits, now) {
					continue
				}
				if prev != nil && prev.Receipts[l.Window] > now {
					continue
				}
				due = append(due, l.Window)
			}
			// Seats of one account share its windows: one ping starts them for every seat.
			if len(due) > 0 && !warmingAccount(warm, a) {
				warm = append(warm, dueWarmup{a, due})
			}
		}
		for _, l := range m.accountQuota(ctx, a.Provider, a.Account, false).Limits {
			if l.ResetsAt > now && (next == 0 || l.ResetsAt < next) {
				next = l.ResetsAt
			}
		}
	}
	if len(warm) > 0 {
		m.warmupInTurn(ctx, warm)
	}
	wait := 20 * time.Minute
	if watched == 0 {
		wait = 30 * time.Minute
	} else if next > 0 {
		wait = time.Until(time.Unix(next+45, 0))
	}
	wait = min(max(wait, 3*time.Minute), 20*time.Minute)
	for _, a := range m.accountList(ctx) {
		m.editKeeper(accountKey(a.Provider, a.Account), func(ks *keepState) { ks.NextCheck = time.Now().Add(wait).Unix() })
	}
	return wait
}

// refillAlerts tells the owner when a 5-hour or weekly window that was in use is full again,
// including early or free resets an agent's company grants.
func (m *Manager) refillAlerts(a Account, prev *keepState, limits []Limit, now int64) {
	for _, l := range limits {
		if !strings.HasPrefix(l.Window, "5h") && !strings.HasPrefix(l.Window, "week") {
			continue
		}
		for _, p := range prev.Limits {
			if p.Window != l.Window || p.UsedPercent < 5 || l.UsedPercent >= 1 {
				continue
			}
			if p.UsedPercent <= l.UsedPercent+4 {
				continue
			}
			body := fmt.Sprintf("Was %.0f%% used, now full.", p.UsedPercent)
			if p.ResetsAt > now+120 {
				body += " Reset early (it was due " + time.Unix(p.ResetsAt, 0).UTC().Format("Jan 2 15:04Z") + ")."
			}
			m.notify(Notice{Kind: NoticeRefill, Title: a.Name + ": " + l.Window + " window is full again", Body: body})
		}
	}
}

// accountWorking reports whether a chat is busy on that account (it starts the window itself).
func (m *Manager) accountWorking(provider, account string) bool {
	for _, info := range m.List() {
		if info.Provider == provider && info.Account == account &&
			(info.Status == StatusWorking || info.Status == StatusWaiting || info.Status == StatusStarting) {
			return true
		}
	}
	return false
}

func (m *Manager) profileWorking(a Account) bool {
	metas := m.seatMetas()
	for _, info := range m.List() {
		if loginFamily(info.Provider) != loginFamily(a.Provider) || !info.busy() {
			continue
		}
		if info.Account == a.Account {
			return true
		}
		label := seatLabel(Account{Account: info.Account}, metas[leaseKey(info.Provider, info.Account)])
		if a.SeatAccount != "" && strings.EqualFold(label, a.SeatAccount) {
			return true
		}
	}
	return false
}

// windowStarted reports whether a 5-hour window's clock already runs: something used it, or
// its reset time is fixed. The readers report a window nobody has started without a reset time
// (agyLimits, codexLimits drop a rolling "now + 5 hours"). The readout is the account's own, so
// it also shows a window that another device, or another name for the same sign-in, started.
func windowStarted(l Limit, now int64) bool {
	return l.UsedPercent >= 1 || l.ResetsAt > now
}

// windowBlocked reports whether a longer window of the same model (or of the whole account)
// is used up, so a ping could not start the 5-hour window and would only fail.
func windowBlocked(l Limit, limits []Limit, now int64) bool {
	model := windowModel(l.Window)
	for _, o := range limits {
		if o.Window == l.Window || strings.HasPrefix(o.Window, "5h") || o.UsedPercent < usedUp {
			continue
		}
		if o.ResetsAt > 0 && o.ResetsAt <= now {
			continue
		}
		if m := windowModel(o.Window); m == "" || m == model {
			return true
		}
	}
	return false
}

// usedUp is the used share at which a window counts as having no quota left (readers round).
const usedUp = 99.5

// windowModel is the model part of a window name such as "Week · Gemini", or "".
func windowModel(window string) string {
	if _, model, ok := strings.Cut(window, "·"); ok {
		return strings.TrimSpace(model)
	}
	return ""
}

// warmupErrorLine keeps the line of an agent's failure output that says what went wrong,
// not the log lines (MCP start-up warnings and the like) printed before it.
func warmupErrorLine(msg string) string {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if rest, ok := strings.CutPrefix(ln, "ERROR:"); ok {
			return strings.TrimSpace(rest)
		}
	}
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || logLinePrefix.MatchString(ln) {
			continue
		}
		return ln
	}
	return strings.TrimSpace(msg)
}

// logLinePrefix matches a timestamped log line such as "2026-12-16T12:51:14Z  WARN …".
var logLinePrefix = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\S*\s+(TRACE|DEBUG|INFO|WARN|ERROR)\b`)

// rollingSlack is how close to "now + 5 hours" a reset time must be to count as a rolling one
// (a window nobody has started) rather than a running clock: read latency and clock skew.
const rollingSlack = 120

// warmupSlot separates the owner's devices' warm-ups of one account: each waits its place in
// the line of paired devices before it pings, then reads the limits again, so the first device
// starts the window and the others see it running and stay quiet. It must exceed rollingSlack
// plus a ping's time.
var warmupSlot = 150 * time.Second

// warmupTurn is this device's place in the line of the owner's devices, which every device
// computes alike from the same paired IDs: laptops and other computers first (by device ID),
// then phones, after a free slot, so a laptop that is awake starts the window and a phone pings
// only when every laptop sleeps (owner, 2026-12-16). A peer whose OS is unknown counts as a
// computer. A borrowed seat waits behind every device: its home device, or any other device
// with a seat of the account, starts the window when it can.
func (m *Manager) warmupTurn(borrowed bool) int {
	var peers []string
	self := ""
	if m.DeviceID != nil && m.PeerIDs != nil {
		self = m.DeviceID()
		peers = m.PeerIDs()
	}
	if self == "" {
		peers = nil
	}
	phone := func(id string) bool { return m.PeerKnownOS != nil && m.PeerKnownOS(id) == "android" }
	selfPhone := firstNonEmpty(m.selfOS, runtime.GOOS) == "android"
	turn, others := 0, 0
	for _, id := range peers {
		if id == self {
			continue
		}
		if m.PeerKind != nil && m.PeerKind(id) == "server" {
			continue // custody-only devices never take a warm-up turn
		}
		others++
		switch {
		case !phone(id) && (selfPhone || id < self):
			turn++ // a computer before this device
		case phone(id) && selfPhone && id < self:
			turn++ // a phone before this phone
		}
	}
	if selfPhone && others > 0 {
		turn++ // the free slot between the computers and the phones
	}
	if borrowed {
		turn += others + 2
	}
	return turn
}

// warmingAccount reports whether another seat of a's account is already due a warm-up.
func warmingAccount(due []dueWarmup, a Account) bool {
	for _, d := range due {
		if loginFamily(d.a.Provider) == loginFamily(a.Provider) && a.SeatAccount != "" &&
			strings.EqualFold(d.a.SeatAccount, a.SeatAccount) {
			return true
		}
	}
	return false
}

// dueWarmup is an account with 5-hour windows nobody has started.
type dueWarmup struct {
	a       Account
	windows []string
}

// warmupInTurn waits for each account's turn, then starts its windows that are still free.
// Every account is read again just before its ping: an earlier device may have started it,
// or so may an earlier ping here when two names share one sign-in.
func (m *Manager) warmupInTurn(ctx context.Context, due []dueWarmup) {
	start := time.Now()
	turns := make([]int, len(due))
	for i, d := range due {
		turns[i] = m.warmupTurn(d.a.BorrowedFrom != "" && !d.a.Assigned)
	}
	order := make([]int, len(due))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool { return turns[order[x]] < turns[order[y]] })
	for n, i := range order {
		d, turn := due[i], turns[i]
		if wait := time.Until(start.Add(time.Duration(turn) * warmupSlot)); wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
		if m.profileWorking(d.a) {
			continue
		}
		if n > 0 || turn > 0 || d.a.Assigned {
			q := m.accountQuotaAge(ctx, d.a.Provider, d.a.Account, 0)
			if q.Error != "" {
				continue
			}
			now := time.Now().Unix()
			var left []string
			for _, w := range d.windows {
				var eligible bool
				for _, l := range q.Limits {
					if l.Window == w {
						eligible = !windowStarted(l, now) && !windowBlocked(l, q.Limits, now)
					}
				}
				if eligible {
					left = append(left, w)
				}
			}
			d.windows = left
		}
		for _, w := range d.windows {
			m.warmup(ctx, d.a, w)
		}
	}
}

// warmupPrompt is the tiny prompt that starts a window.
const warmupPrompt = "Reply with just: OK"

// warmup starts an account's free 5-hour window with one tiny prompt at the lowest effort and
// records a receipt so the window is never pinged twice.
func (m *Manager) warmup(ctx context.Context, a Account, window string) error {
	p, err := m.provider(a.Provider)
	if err != nil {
		return err
	}
	b := m.heldBorrow(a.Provider, a.Account)
	var path string
	if b != nil && b.Assigned {
		if m.PeerJSON == nil {
			return fmt.Errorf("%w: the seat Hub is unavailable", ErrBusy)
		}
		path = Prefix + "/signins/" + b.Provider + "/" + b.Name + "/lend"
		var claim LendReply
		err := m.PeerJSON(ctx, b.Peer, http.MethodPost, path, LendRequest{
			Action: "warmup-claim", Lease: b.ID, Window: window,
		}, &claim)
		if err != nil {
			return err
		}
		if !claim.WarmupGranted {
			m.mergeWarmup(a.Provider, a.Account, claim.Warmup)
			return fmt.Errorf("%w: this profile's warm-up is already covered by another seat", ErrBusy)
		}
	}
	set := m.Settings()
	err = m.ping(ctx, p, a.Account, window, set)
	now := time.Now().Unix()
	// Read the limits again so the receipt ends with the window Covey started.
	q := m.accountQuota(ctx, a.Provider, a.Account, true)
	until := now + 5*3600
	for _, l := range q.Limits {
		if l.Window == window && l.ResetsAt > now {
			until = l.ResetsAt
		}
	}
	key := accountKey(a.Provider, a.Account)
	logLine := map[string]any{"chat_warmup": key, "window": window, "until": time.Unix(until, 0).UTC().Format(time.RFC3339)}
	if err != nil {
		logLine["error"] = clipN(err.Error(), 200)
	}
	if b, e := json.Marshal(logLine); e == nil {
		fmt.Fprintln(os.Stderr, string(b))
	}
	m.editKeeper(key, func(ks *keepState) {
		if err != nil {
			ks.WarmupError = clipN(warmupErrorLine(err.Error()), 300)
			// Try again in half an hour, not every tick.
			ks.Receipts[window] = now + 1800
			return
		}
		ks.WarmupError = ""
		ks.Warmed = now
		ks.Receipts[window] = until
		ks.Limits = q.Limits
	})
	m.quotaMu.Lock()
	if q2, ok := m.quotas[key]; ok {
		q2.Warmed = now
		m.quotas[key] = q2
	}
	m.quotaMu.Unlock()
	if path != "" {
		_ = m.PeerJSON(ctx, b.Peer, http.MethodPost, path, LendRequest{
			Action: "report-quota", Lease: b.ID, Quota: m.localQuota(a.Provider, a.Account),
			Warmup: m.warmupReceipts(a.Provider, a.Account),
		}, &LendReply{})
	}
	// Silent by design (owner, 2026-12-13): Accounts shows the last ping and the window's end.
	return err
}

// ping sends the warm-up prompt in a throwaway folder, read-only, with the cheapest model.
func (m *Manager) ping(ctx context.Context, p Provider, account, window string, set Settings) error {
	if err := m.denyProviderRun(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "covey-warmup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	ap, release, err := m.prepareAccount(ctx, p, account)
	if err != nil {
		return err
	}
	release()
	defer ap.finish()
	run := func(args ...string) error {
		cmd, err := m.Launcher.command(ctx, Provider{ID: ap.ID, Name: ap.Name, Command: ap.Command[:1], Env: ap.Env}, dir, args...)
		if err != nil {
			return err
		}
		cmd.Stdin = nil
		if ap.Protocol == ProtoClaude {
			cmd.Env = filterEnv(cmd.Env, "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION")
		}
		b, err := cmd.CombinedOutput()
		if err != nil {
			text := strings.TrimSpace(ansiRE.ReplaceAllString(string(b), ""))
			if text != "" {
				return errors.New(lastLines(text, 3))
			}
			return err
		}
		return nil
	}
	switch p.ID {
	case "claude":
		model := firstNonEmpty(set.WarmupModels["claude"], "haiku")
		return run("-p", warmupPrompt, "--model", model, "--tools", "")
	case "codex":
		model := set.WarmupModels["codex"]
		effort := "low"
		if model == "" {
			model, effort = m.codexCheapModel(ctx, ap)
		}
		args := []string{"exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only"}
		if model != "" {
			args = append(args, "-m", model)
		}
		if effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+effort)
		}
		return run(append(args, warmupPrompt)...)
	case "agy":
		group := "gemini"
		if strings.Contains(window, "other") {
			group = "3p"
		}
		model := set.WarmupModels["agy/"+group]
		if model == "" {
			model = map[string]string{"gemini": "gemini-4-hydrogen-low", "3p": "claude-sonnet-5-5-low"}[group]
		}
		err := run("-p", warmupPrompt, "--model", model, "--effort", "none", "--disable-slash-commands")
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "effort") {
			err = run("-p", warmupPrompt, "--model", model, "--disable-slash-commands")
		}
		return err
	}
	return fmt.Errorf("Covey cannot warm up %s", p.Name)
}

// codexCheapModel picks Codex's fast, affordable model and its lowest effort.
func (m *Manager) codexCheapModel(ctx context.Context, p Provider) (string, string) {
	cmd, stdin, conn, closed, err := startCodex(ctx, m, p, envValue(m.Launcher.environ(), "HOME"), nil, nil, nil)
	if err != nil {
		return "", "low"
	}
	defer func() {
		_ = stdin.Close()
		_ = killGroup(cmd, true)
		<-closed
	}()
	var models struct {
		Data []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
			Hidden      bool   `json:"hidden"`
			IsDefault   bool   `json:"isDefault"`
			Efforts     []struct {
				Effort string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if conn.Call(ctx, "model/list", map[string]any{}, &models) != nil {
		return "", "low"
	}
	type cand struct {
		id, effort string
		score      int
	}
	var list []cand
	rank := map[string]int{"none": 0, "minimal": 1, "low": 2, "medium": 3}
	for _, md := range models.Data {
		if md.Hidden {
			continue
		}
		c := cand{id: md.ID, effort: "low"}
		best := 99
		for _, e := range md.Efforts {
			if r, ok := rank[e.Effort]; ok && r < best {
				best, c.effort = r, e.Effort
			}
		}
		text := strings.ToLower(md.ID + " " + md.Description)
		for _, w := range []string{"mini", "nano", "luna", "fast", "affordable", "cheap", "lite", "small"} {
			if strings.Contains(text, w) {
				c.score += 2
			}
		}
		if strings.Contains(text, "legacy") {
			c.score--
		}
		if md.IsDefault {
			c.score++
		}
		list = append(list, c)
	}
	if len(list) == 0 {
		return "", "low"
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	return list[0].id, list[0].effort
}

// WarmupNow starts an account's free 5-hour windows at once (the owner asked).
func (m *Manager) WarmupNow(provider, account string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	if m.assignmentHub() {
		_, err := m.hubWarmupProfile(ctx, provider, account, "", "", true)
		return err
	}
	if err := m.denyProviderRun(); err != nil {
		return err
	}
	if b := m.heldBorrow(provider, account); b != nil && b.Assigned && m.onHubPolicy() && !m.hubDown() && m.PeerJSON != nil {
		meta := m.seatMetas()[leaseKey(provider, account)]
		var res hubWarmupResult
		if err := m.PeerJSON(ctx, m.hubID(), http.MethodPost, Prefix+"/seat-hub/warmup-profile",
			hubSeatRequest{Provider: provider, Name: b.Name, Account: firstNonEmpty(meta.Account, borrowLabel(b.Name))}, &res); err == nil {
			return nil
		} else if refused(err) {
			return err
		}
	}
	for _, a := range m.accountList(ctx) {
		if a.Provider != provider || a.Account != account {
			continue
		}
		if !a.CanWarmup {
			return fmt.Errorf("%w: %s has no 5-hour window Covey can start", ErrBadRequest, a.Name)
		}
		if m.profileWorking(a) {
			return fmt.Errorf("%w: a chat is already using this profile", ErrBusy)
		}
		q := m.accountQuota(ctx, provider, account, true)
		if q.Error != "" {
			return errors.New(q.Error)
		}
		started, blocked := 0, 0
		now := time.Now().Unix()
		for _, l := range q.Limits {
			if !strings.HasPrefix(l.Window, "5h") || windowStarted(l, now) {
				continue
			}
			if windowBlocked(l, q.Limits, now) {
				blocked++
				continue
			}
			if err := m.warmup(ctx, a, l.Window); err != nil {
				return err
			}
			started++
		}
		if started == 0 && blocked > 0 {
			return fmt.Errorf("%w: %s has no quota left this week or month; a warm-up would only fail", ErrBadRequest, a.Name)
		}
		if started == 0 {
			return fmt.Errorf("%w: no free 5-hour window to start (it is already running)", ErrBadRequest)
		}
		if ks := m.keeperState()[accountKey(provider, account)]; ks != nil && ks.WarmupError != "" {
			return errors.New(ks.WarmupError)
		}
		return nil
	}
	return fmt.Errorf("%w: no such account", ErrBadRequest)
}
