// Protocol checks that keep the agent drivers honest across daily CLI updates: Covey records message types a CLI sends that it does not handle, and when an installed CLI's version changes it runs a two-turn chat on the cheapest model and alerts the owner if anything broke.
package agentchat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// NoticeSmoke is a failed (or recovered) protocol check.
const NoticeSmoke = "smoke"

// SmokeResult is the last protocol check of one agent.
type SmokeResult struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Account  string `json:"account,omitempty"`
	Version  string `json:"version,omitempty"`
	At       int64  `json:"at"`
	OK       bool   `json:"ok"`
	// Skipped: no login could run a turn (out of quota or signed out), so the protocol was not
	// tested. It is not a failure, and the check runs again later.
	Skipped bool `json:"skipped,omitempty"`
	// RetryAt: a skip because the login is out of quota runs again only after the reset the
	// agent named (a month-long quota must not be tried every few hours).
	RetryAt int64    `json:"retry_at,omitempty"`
	Error   string   `json:"error,omitempty"`
	Seconds float64  `json:"seconds,omitempty"`
	Passed  []string `json:"passed,omitempty"`
	Unknown []string `json:"unknown,omitempty"` // message types the CLI sent that Covey does not handle
	Running bool     `json:"running,omitempty"`
}

type smokeState struct {
	Results  map[string]SmokeResult `json:"results,omitempty"`  // provider → last check
	Binaries map[string]string      `json:"binaries,omitempty"` // provider → binary path, size and mtime
	Versions map[string]string      `json:"versions,omitempty"` // provider → last version checked
}

// Known message types per protocol: anything else is recorded as unknown.
var knownTypes = map[string]map[string]bool{
	"claude": set("control_response", "control_request", "system", "stream_event", "assistant", "user",
		"rate_limit_event", "result", "keep_alive", "tool_progress", "auth_status", "conversation_reset"),
	"claude/system": set("init", "compact_boundary", "background_tasks_changed", "task_started", "task_updated",
		"task_notification", "status", "hook_started", "hook_progress", "hook_response", "api_retry",
		"tip", "offer", "alert", "warning", "notice", "announcement", "informational", "local_command_output", "files_persisted", "commands_changed", "notification",
		"model_refusal_fallback", "model_fallback", "model_consent_fallback", "model_refusal_no_fallback", "permission_denied", "session_writes_lost",
		"session_state_changed", "mirror_error", "task_progress"),
	"codex": set("turn/started", "item/started", "item/completed", "item/agentMessage/delta",
		"item/reasoning/summaryTextDelta", "item/reasoning/textDelta", "item/reasoning/summaryPartAdded",
		"item/commandExecution/outputDelta", "turn/plan/updated", "thread/name/updated", "thread/tokenUsage/updated",
		"account/rateLimits/updated", "error", "turn/completed", "thread/started", "thread/status/changed",
		"item/fileChange/outputDelta", "item/mcpToolCall/progress", "turn/diff/updated", "mcpServer/startupStatus/updated",
		"account/updated", "thread/compacted", "codex/event", "serverRequest/resolved", "thread/archived",
		"thread/unarchived", "item/plan/delta", "deprecationNotice", "configWarning", "thread/closed",
		"warning", "guardianWarning", "model/rerouted", "remoteControl/status/changed"),
	"codex/item": set("userMessage", "agentMessage", "plan", "reasoning", "commandExecution", "fileChange",
		"mcpToolCall", "webSearch", "collabAgentToolCall", "contextCompaction", "imageView", "enteredReviewMode",
		"exitedReviewMode", "hookPrompt", "dynamicToolCall", "imageGeneration"),
	"acp": set("agent_message_chunk", "agent_thought_chunk", "user_message_chunk", "tool_call", "tool_call_update",
		"plan", "current_mode_update", "config_option_update", "session_info_update", "usage_update",
		"available_commands_update"),
}

func set(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// noteType records a message type from provider's CLI when Covey does not handle it.
func (m *Manager) noteType(provider, kind, typ string) {
	if typ == "" || knownTypes[kind][typ] {
		return
	}
	key := kind + ":" + typ
	m.unknownMu.Lock()
	defer m.unknownMu.Unlock()
	if m.unknown == nil {
		m.unknown = map[string]map[string]int{}
	}
	if m.unknown[provider] == nil {
		m.unknown[provider] = map[string]int{}
	}
	m.unknown[provider][key]++
}

func (m *Manager) unknownTypes(provider string) []string {
	m.unknownMu.Lock()
	defer m.unknownMu.Unlock()
	var out []string
	for k, n := range m.unknown[provider] {
		out = append(out, fmt.Sprintf("%s ×%d", k, n))
	}
	sort.Strings(out)
	return out
}

func (m *Manager) smokeFile() string { return filepath.Join(m.State, "agentchat", "smoke.json") }

func readJSON(path string, v any) {
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, v)
	}
}

func writeJSON(path string, v any) {
	if b, err := json.Marshal(v); err == nil {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		_ = writeAtomic(path, b)
	}
}

func (m *Manager) smokeState() smokeState {
	m.smokeMu.Lock()
	defer m.smokeMu.Unlock()
	var s smokeState
	readJSON(m.smokeFile(), &s)
	if s.Results == nil {
		s.Results = map[string]SmokeResult{}
	}
	if s.Binaries == nil {
		s.Binaries = map[string]string{}
	}
	if s.Versions == nil {
		s.Versions = map[string]string{}
	}
	return s
}

func (m *Manager) editSmoke(f func(*smokeState)) {
	s := m.smokeState()
	f(&s)
	m.smokeMu.Lock()
	defer m.smokeMu.Unlock()
	writeJSON(m.smokeFile(), s)
}

// SmokeResults lists the last check of every installed agent, with the unknown message types
// seen since the agent started.
func (m *Manager) SmokeResults() []SmokeResult {
	st := m.smokeState()
	var out []SmokeResult
	for _, ps := range m.Providers() {
		if !ps.Available {
			continue
		}
		r, ok := st.Results[ps.ID]
		if !ok {
			r = SmokeResult{Provider: ps.ID, Name: ps.Name, Version: st.Versions[ps.ID]}
		}
		r.Unknown = m.unknownTypes(ps.ID)
		m.smokeMu.Lock()
		r.Running = m.smokeRunning[ps.ID]
		m.smokeMu.Unlock()
		out = append(out, r)
	}
	return out
}

var versionRE = regexp.MustCompile(`\d+\.\d+(\.\d+)?([-.+][0-9A-Za-z.]+)?`)

// cliVersion runs `<program> --version` for a provider.
func (m *Manager) cliVersion(ctx context.Context, p Provider) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd, err := m.Launcher.command(ctx, Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: p.Env},
		envValue(m.Launcher.environ(), "HOME"), "--version")
	if err != nil {
		return ""
	}
	b, _ := cmd.CombinedOutput()
	return versionRE.FindString(string(b))
}

// binaryStamp identifies the installed program (path, size, mtime) without running it.
func (m *Manager) binaryStamp(p Provider) string {
	path := m.Launcher.lookPath(p.Command[0])
	if path == "" {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%s %d %d", path, st.Size(), st.ModTime().Unix())
}

// smokeTick checks for changed CLIs and runs the checks of the ones whose version changed.
func (m *Manager) smokeTick(ctx context.Context) {
	if !m.Settings().SmokeEnabled() || m.custodyOnly() {
		return
	}
	st := m.smokeState()
	for _, ps := range m.Providers() {
		if !ps.Available || ps.Custom {
			continue
		}
		last := st.Results[ps.ID]
		again := last.Skipped && time.Since(time.Unix(last.At, 0)) > smokeSkipWait && time.Now().Unix() >= last.RetryAt
		stamp := m.binaryStamp(ps.Provider)
		if !again && (stamp == "" || stamp == st.Binaries[ps.ID]) {
			continue
		}
		v := m.cliVersion(ctx, ps.Provider)
		m.editSmoke(func(s *smokeState) { s.Binaries[ps.ID] = stamp })
		if !again && (v == "" || v == st.Versions[ps.ID]) {
			continue
		}
		m.RunSmoke(ctx, ps.ID)
	}
}

// RunSmoke checks one agent now: a chat on its cheapest model must start, answer two prompts
// and finish each turn. A failure (or a recovery) sends a notice.
func (m *Manager) RunSmoke(ctx context.Context, provider string) SmokeResult {
	if err := m.denyProviderRun(); err != nil {
		return SmokeResult{Provider: provider, Error: err.Error()}
	}
	p, err := m.provider(provider)
	if err != nil {
		return SmokeResult{Provider: provider, Error: err.Error()}
	}
	m.smokeMu.Lock()
	if m.smokeRunning == nil {
		m.smokeRunning = map[string]bool{}
	}
	if m.smokeRunning[provider] {
		m.smokeMu.Unlock()
		return SmokeResult{Provider: provider, Name: p.Name, Running: true}
	}
	m.smokeRunning[provider] = true
	m.smokeMu.Unlock()
	defer func() {
		m.smokeMu.Lock()
		delete(m.smokeRunning, provider)
		m.smokeMu.Unlock()
	}()
	prev := m.smokeState().Results[provider]
	// The first signed-in login: the default, then the agent's other logins.
	accounts := m.smokeAccounts(ctx, provider)
	// A broken protocol fails on every login; one login failing (signed out, not eligible, out
	// of quota) is that login's problem, so try up to three.
	var r, first SmokeResult
	var others []string
	retryAt := int64(-1) // the earliest any tried login can run again (0: no known reset)
	for i, a := range accounts {
		if i == 3 {
			break
		}
		r = m.smoke(ctx, p, a)
		if r.OK {
			break
		}
		if retryAt < 0 || r.RetryAt < retryAt {
			retryAt = r.RetryAt
		}
		// A real failure outranks a login that could not run a turn.
		if first.At == 0 || (first.Skipped && !r.Skipped) {
			first = r
		}
		others = append(others, firstNonEmpty(a, "default")+": "+clipN(r.Error, 120))
	}
	if !r.OK && first.At > 0 {
		r = first
		r.RetryAt = max(retryAt, 0)
	}
	if r.OK && len(others) > 0 {
		r.Passed = append(r.Passed, "other logins failed: "+strings.Join(others, "; "))
	}
	r.Unknown = m.unknownTypes(provider)
	m.editSmoke(func(s *smokeState) {
		s.Results[provider] = r
		if r.Version != "" && !r.Skipped {
			s.Versions[provider] = r.Version
		}
	})
	switch {
	case r.Skipped:
	case !r.OK:
		body := r.Error
		if r.Version != "" {
			body = p.Name + " " + r.Version + ": " + body
		}
		m.notify(Notice{Kind: NoticeSmoke, Title: p.Name + ": Covey's chat check failed", Body: body})
	case prev.At > 0 && !prev.OK && !prev.Skipped:
		m.notify(Notice{Kind: NoticeSmoke, Title: p.Name + ": Covey's chat check passes again", Body: r.Version})
	}
	return r
}

const smokeMarker = "covey-smoke-ok"

// smokeSkipWait is how long a check that no login could run waits before it runs again.
var smokeSkipWait = 6 * time.Hour

// resetAtRE finds the reset an agent names in a quota error, such as Qwen's "The quota will
// reset at 12-20 16:00:00 UTC" (the year is left out).
var resetAtRE = regexp.MustCompile(`(?i)resets?\s+(?:at|on)\s+(?:(\d{4})-)?(\d{1,2})-(\d{1,2})[ T](\d{1,2}):(\d{2})(?::(\d{2}))?\s*(?:UTC|Z)?`)

// limitResetAt is when a quota error says the quota comes back (UTC), or 0 when it names no
// time. A date without a year is the next such date after now.
func limitResetAt(text string, now time.Time) int64 {
	g := resetAtRE.FindStringSubmatch(text)
	if g == nil {
		return 0
	}
	n := func(s string) int { v, _ := strconv.Atoi(s); return v }
	year := now.UTC().Year()
	if g[1] != "" {
		year = n(g[1])
	}
	at := time.Date(year, time.Month(n(g[2])), n(g[3]), n(g[4]), n(g[5]), n(g[6]), 0, time.UTC)
	if g[1] == "" && at.Before(now.Add(-24*time.Hour)) {
		at = at.AddDate(1, 0, 0)
	}
	return at.Unix()
}

var signInRE = regexp.MustCompile(`(?i)not logged in|log ?in|sign ?in|unauthori[sz]ed|authentication required|\b401\b|not eligible|credentials`)

func signInError(msg string) bool { return msg != "" && signInRE.MatchString(msg) }

func (m *Manager) smoke(ctx context.Context, p Provider, account string) SmokeResult {
	start := time.Now()
	r := SmokeResult{Provider: p.ID, Name: p.Name, Account: account, At: start.Unix(), Version: m.cliVersion(ctx, p)}
	fail := func(format string, a ...any) SmokeResult {
		r.Error = fmt.Sprintf(format, a...)
		r.Skipped = isLimitError(r.Error) || signInError(r.Error) || isTransientError(r.Error)
		if isLimitError(r.Error) {
			r.RetryAt = limitResetAt(r.Error, start)
		}
		r.Seconds = time.Since(start).Seconds()
		return r
	}
	dir, err := os.MkdirTemp("", "covey-smoke-")
	if err != nil {
		return fail("%v", err)
	}
	defer os.RemoveAll(dir)
	req := CreateRequest{Provider: p.ID, Cwd: dir, Title: "Covey check", Interaction: ModeUnattended, quiet: true, Account: account,
		Prompt: "This is an automatic connection check. Do not use any tool. Reply with exactly: " + smokeMarker}
	switch p.ID {
	case "claude", "claude-acp":
		req.Model = "haiku"
	case "codex":
		req.Model, req.Effort = m.codexCheapModel(ctx, p)
	case "agy":
		req.Model = firstNonEmpty(m.Settings().WarmupModels["agy/gemini"], "gemini-4-hydrogen-low")
	}
	info, err := m.Create(req)
	if err != nil {
		return fail("could not start a chat: %v", err)
	}
	defer func() { _ = m.Delete(info.ID) }()
	r.Passed = append(r.Passed, "chat created")
	wait := func(marker string) error {
		deadline := time.Now().Add(4 * time.Minute)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s, err := m.Get(info.ID)
			if err != nil {
				return err
			}
			ev := s.Events(ctx, 0, 0)
			if ev.Info.Status == StatusError {
				return fmt.Errorf("the chat failed: %s", firstNonEmpty(ev.Info.Activity, lastError(ev.Items)))
			}
			if ev.Info.Status == StatusIdle {
				if e := turnError(ev.Items); e != "" {
					return fmt.Errorf("the turn ended with an error: %s", clipN(e, 300))
				}
			}
			got := false
			for _, it := range ev.Items {
				if it.Kind == KindText && strings.Contains(it.Text, marker) {
					got = true
				}
				if it.Kind == KindRequest && it.Request != nil && it.Request.State == "open" {
					return fmt.Errorf("the agent asked for permission or a question: %s", it.Request.Title)
				}
			}
			if got && ev.Info.Status == StatusIdle {
				return nil
			}
			time.Sleep(500 * time.Millisecond)
		}
		return fmt.Errorf("no reply containing %q within 4 minutes", marker)
	}
	if err := wait(smokeMarker); err != nil {
		return fail("first turn: %v", err)
	}
	r.Passed = append(r.Passed, "first turn answered and finished")
	if s, err := m.Get(info.ID); err == nil && s.Info().NativeID != "" {
		r.Passed = append(r.Passed, "session ID reported")
	}
	if err := m.Prompt(info.ID, "Reply with exactly: covey-smoke-two"); err != nil {
		return fail("second prompt: %v", err)
	}
	if err := wait("covey-smoke-two"); err != nil {
		return fail("second turn: %v", err)
	}
	r.Passed = append(r.Passed, "second turn answered and finished")
	r.OK = true
	r.Seconds = time.Since(start).Seconds()
	return r
}

// turnError is the error the last turn ended with, if any: an error item after the last
// message sent.
func turnError(items []Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		switch items[i].Kind {
		case KindUser:
			return ""
		case KindError:
			return items[i].Text
		}
	}
	return ""
}

func lastError(items []Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == KindError {
			return items[i].Text
		}
	}
	return ""
}

// smokeAccounts orders an agent's sign-ins for a check: ones whose limits read fine first, ones
// whose last limit read failed to sign in (or is not eligible) last.
func (m *Manager) smokeAccounts(ctx context.Context, provider string) []string {
	var good, bad []string
	seen := map[string]bool{}
	add := func(a string) {
		if seen[a] {
			return
		}
		seen[a] = true
		m.quotaMu.Lock()
		q, ok := m.quotas[accountKey(loginFamily(provider), a)]
		m.quotaMu.Unlock()
		if ok && signInError(q.Error) {
			bad = append(bad, a)
		} else {
			good = append(good, a)
		}
	}
	var listed []string
	for _, a := range m.accountList(ctx) {
		if a.Provider == loginFamily(provider) {
			listed = append(listed, a.Account)
		}
	}
	if len(listed) == 0 {
		listed = []string{""}
	}
	for _, a := range listed {
		add(a)
	}
	return append(good, bad...)
}
