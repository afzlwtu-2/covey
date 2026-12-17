// An agent's own default sign-in is left out of the account lists when it is the same account as a sign-in Covey holds (aisw copies, the terminal's keyring item) or holds no sign-in while others exist, so New chat and the Agents tab show each account once.
package agentchat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// defaultSignin is what an agent's default sign-in is, next to the sign-ins Covey holds.
type defaultSignin struct {
	same      string // the held sign-in it is the same account as
	signedOut bool   // it holds no sign-in at all
}

var (
	defaultSigninMu    sync.Mutex
	defaultSigninCache = map[string]struct {
		at time.Time
		v  defaultSignin
	}{}
)

// defaultSigninAge keeps a reading this long: the Antigravity check runs secret-tool.
const defaultSigninAge = 2 * time.Minute

// hideDefault reports whether the provider's default sign-in should be left out, given the
// other sign-ins listed for it.
func (m *Manager) hideDefault(provider string, others []string) bool {
	if len(others) == 0 {
		return false // the only way to use the agent, and to sign it in
	}
	d := m.defaultSignin(provider)
	return d.signedOut || d.same != ""
}

func (m *Manager) defaultSignin(provider string) defaultSignin {
	key := m.State + "\x00" + provider
	defaultSigninMu.Lock()
	if c, ok := defaultSigninCache[key]; ok && time.Since(c.at) < defaultSigninAge {
		defaultSigninMu.Unlock()
		return c.v
	}
	defaultSigninMu.Unlock()
	var v defaultSignin
	switch provider {
	case "codex":
		v = m.codexDefault()
	case "claude":
		v = m.claudeDefault()
	case "agy":
		v = m.agyDefault()
	case "qwen":
		auth := qwenAuthSetting(m.defaultLoanDir("qwen"))
		if auth == "" || auth == "qwen-oauth" || auth == "qwen-subscription" {
			env := m.Launcher.environ()
			v.signedOut = qwenLoanFile(m.defaultLoanDir("qwen")) == "" &&
				envValue(env, "OPENAI_API_KEY") == "" && envValue(env, "QWEN_API_KEY") == "" &&
				envValue(env, "DASHSCOPE_API_KEY") == "" && envValue(env, "ANTHROPIC_API_KEY") == ""
		}
	}
	defaultSigninMu.Lock()
	defaultSigninCache[key] = struct {
		at time.Time
		v  defaultSignin
	}{time.Now(), v}
	defaultSigninMu.Unlock()
	return v
}

// configDir is the agent's own configuration folder for its default sign-in.
func (m *Manager) configDir(env, dir string) string {
	if d := envValue(m.Launcher.environ(), env); d != "" {
		return d
	}
	return filepath.Join(m.home(), dir)
}

// codexIdentity names the ChatGPT account in a Codex auth.json: its account id and the email
// in its id token. Empty when the file holds no ChatGPT sign-in.
func codexIdentity(path string) string {
	var f struct {
		Tokens struct {
			AccountID string `json:"account_id"`
			IDToken   string `json:"id_token"`
		} `json:"tokens"`
	}
	readJSON(path, &f)
	if f.Tokens.AccountID == "" {
		return ""
	}
	return f.Tokens.AccountID + "\x00" + jwtEmail(f.Tokens.IDToken)
}

// jwtEmail reads the email claim of a JWT without checking it (it only compares accounts).
func jwtEmail(tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var c struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(raw, &c)
	return c.Email
}

func (m *Manager) codexDefault() defaultSignin {
	path := filepath.Join(m.configDir("CODEX_HOME", ".codex"), "auth.json")
	if _, err := os.Stat(path); err != nil {
		return defaultSignin{signedOut: envValue(m.Launcher.environ(), "OPENAI_API_KEY") == ""}
	}
	id := codexIdentity(path)
	if id == "" {
		return defaultSignin{} // an API key sign-in: its own account
	}
	for _, n := range m.coveySignins("codex") {
		held := filepath.Join(m.signinDir("codex", n), "auth.json")
		if codexIdentity(held) == id {
			syncCodexCopies(path, held)
			return defaultSignin{same: n}
		}
	}
	return defaultSignin{}
}

// codexRefreshed is when Codex last refreshed the tokens in an auth.json.
func codexRefreshed(path string) time.Time {
	var f struct {
		LastRefresh string `json:"last_refresh"`
	}
	readJSON(path, &f)
	t, _ := time.Parse(time.RFC3339Nano, f.LastRefresh)
	return t
}

// syncCodexCopies keeps two auth.json files of one ChatGPT account (the terminal's default
// sign-in and the Covey sign-in) on the newest tokens. Codex rotates its refresh token, so
// whichever copy refreshed first leaves the other one signed out: a Covey copy made from an
// aisw profile stopped reading limits once the terminal refreshed (2026-12-13, codex/gem).
func syncCodexCopies(a, b string) {
	ta, tb := codexRefreshed(a), codexRefreshed(b)
	from, to := a, b
	switch {
	case ta.After(tb):
	case tb.After(ta):
		from, to = b, a
	default:
		return
	}
	raw, err := os.ReadFile(from)
	if err != nil || codexIdentity(from) == "" {
		return
	}
	if real, err := filepath.EvalSymlinks(to); err == nil {
		to = real
	}
	_ = writeAtomic(to, raw)
}

// claudeRefresh is the OAuth refresh token of a Claude Code credentials file.
func claudeRefresh(path string) string {
	var f struct {
		OAuth struct {
			Refresh string `json:"refreshToken"`
		} `json:"claudeAiOauth"`
	}
	readJSON(path, &f)
	return f.OAuth.Refresh
}

func (m *Manager) claudeDefault() defaultSignin {
	env := m.Launcher.environ()
	if envValue(env, "ANTHROPIC_API_KEY") != "" || envValue(env, "CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return defaultSignin{}
	}
	path := filepath.Join(m.configDir("CLAUDE_CONFIG_DIR", ".claude"), ".credentials.json")
	if _, err := os.Stat(path); err != nil {
		return defaultSignin{signedOut: true}
	}
	if r := claudeRefresh(path); r != "" {
		for _, n := range m.coveySignins("claude") {
			if claudeRefresh(filepath.Join(m.signinDir("claude", n), ".credentials.json")) == r {
				return defaultSignin{same: n}
			}
		}
	}
	return defaultSignin{}
}

// agyEmail is the account email in an Antigravity keyring value.
func agyEmail(value []byte) string {
	var v struct {
		Email string `json:"id_token_email"`
	}
	_ = json.Unmarshal(bytes.TrimSpace(value), &v)
	return v.Email
}

// agyDefault compares the desktop keyring's Antigravity item (the terminal's sign-in) with the
// accounts Covey holds. Without secret-tool nothing is known and the default stays listed.
func (m *Manager) agyDefault() defaultSignin {
	tool := m.Launcher.lookPath("secret-tool")
	if tool == "" {
		return defaultSignin{}
	}
	names := m.coveyAgyAccounts()
	sort.Strings(names)
	if len(names) == 0 {
		out, err := m.lookupDesktopAgyItem(tool, ssStored{Attributes: map[string]string{"service": "gemini", "username": "antigravity"}})
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			return defaultSignin{signedOut: true}
		}
		return defaultSignin{}
	}
	for i, n := range names {
		item, ok := m.agySecret(n)
		if !ok {
			continue
		}
		email := agyEmail(item.Value)
		if email == "" {
			continue
		}
		out, err := m.lookupDesktopAgyItem(tool, item)
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			if i == 0 && err == nil {
				// The keyring answered and holds no Antigravity sign-in.
				return defaultSignin{signedOut: true}
			}
			continue
		}
		if agyEmail(out) == email {
			return defaultSignin{same: n}
		}
	}
	return defaultSignin{}
}

func (m *Manager) lookupDesktopAgyItem(tool string, item ssStored) ([]byte, error) {
	keys := make([]string, 0, len(item.Attributes))
	for k := range item.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	args := []string{"lookup"}
	for _, k := range keys {
		args = append(args, k, item.Attributes[k])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = m.Launcher.environ()
	return cmd.Output()
}
