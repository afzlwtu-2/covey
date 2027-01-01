// Signing an account in from Covey's screen: `agy login --no-browser` against a new private keyring, `claude auth login` and `codex login --device-auth` against a new sign-in folder (Qwen Code: qwenlogin.go); Covey shows the URL (and Codex's one-time code) and passes back a pasted code, so it works from another device and without a browser or system keyring here.
package agentchat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// AgyLogin is a sign-in in progress.
type AgyLogin struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	URL      string `json:"url"`            // open it and sign in
	Code     string `json:"code,omitempty"` // Codex, Qwen Code: the one-time code that page asks for or shows
	// NeedsCode: send back the code the page shows (Antigravity, Claude); otherwise just
	// finish once the page says the sign-in worked (Codex, Qwen Code).
	NeedsCode bool `json:"needs_code"`
}

type agyLoginRun struct {
	AgyLogin
	stdin io.WriteCloser
	out   *tailBuffer
	done  chan struct{}
	err   error
	hold  func()
	stop  func()
}

// agyLoginTimeout is how long a sign-in waits for its code.
var agyLoginTimeout = 10 * time.Minute

var (
	agyURLRE   = regexp.MustCompile(`https://accounts\.google\.com/\S+`)
	loginURLRE = regexp.MustCompile(`https://(claude\.ai|console\.anthropic\.com|platform\.claude\.com|auth\.openai\.com)/\S+`)
	oscRE      = regexp.MustCompile("\x1b\\][^\x07\x1b]*(\x07|\x1b\\\\)")
	deviceRE   = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,6}\b`)
)

// StartAgyLogin starts signing account in to Antigravity in its own keyring.
func (m *Manager) StartAgyLogin(ctx context.Context, account string) (AgyLogin, error) {
	return m.StartSignin(ctx, "agy", account, false)
}

// StartSignin starts signing account in to provider (agy, claude, codex or qwen) and returns the URL
// to open. again signs an existing Covey sign-in in anew (its token expired or was revoked).
func (m *Manager) StartSignin(ctx context.Context, provider, account string, again bool) (AgyLogin, error) {
	if err := m.denyProviderRun(); err != nil {
		return AgyLogin{}, err // sign in on a device: it gives the seat to the Hub
	}
	if provider == "" {
		provider = "agy"
	}
	if !slices.Contains([]string{"agy", "claude", "codex", "qwen"}, provider) {
		return AgyLogin{}, fmt.Errorf("%w: Covey signs in Antigravity, Claude Code, Codex and Qwen Code accounts", ErrBadRequest)
	}
	own := account == "" && again && provider != "agy" // the device's own sign-in
	if own && m.onHubPolicy() {
		return AgyLogin{}, fmt.Errorf("%w: this device uses the Hub for seats; give the sign-in a name so it moves to the Hub", ErrBadRequest)
	}
	if !own && !loginNameRE.MatchString(account) {
		return AgyLogin{}, fmt.Errorf("%w: an account name is up to 48 letters, digits and . _ @ -", ErrBadRequest)
	}
	p, err := m.provider(provider)
	if err != nil {
		return AgyLogin{}, err
	}
	if own {
		// Signs the CLI's own folder in again, as `claude auth login` / `codex login` in a terminal would.
	} else if again {
		if !m.isCoveySignin(provider, account) {
			return AgyLogin{}, fmt.Errorf("%w: %s has no sign-in %q to sign in again", ErrBadRequest, p.Name, account)
		}
		if err := m.checkNotLent(provider, account); err != nil {
			return AgyLogin{}, err
		}
	} else if m.isCoveySignin(provider, account) || m.login(provider, account) != nil || m.borrowed(provider, account) != nil {
		return AgyLogin{}, fmt.Errorf("%w: %s already has a sign-in %q; pick another name", ErrBadRequest, p.Name, account)
	}
	if !own || provider != "agy" {
		m.lendMu.Lock()
		if m.leases()[leaseKey(provider, account)].active() {
			m.lendMu.Unlock()
			return AgyLogin{}, fmt.Errorf("%w: return the sign-in before signing in again", ErrBusy)
		}
		dir := m.loanDir(provider, account)
		if own {
			dir = m.defaultLoanDir(provider)
		}
		release := m.pinSigninLocked(dir)
		m.lendMu.Unlock()
		defer release()
	}
	m.agyLoginMu.Lock()
	for _, r := range m.agyLogins {
		if r.Account == account && (r.Provider == provider || account != "") {
			m.agyLoginMu.Unlock()
			return AgyLogin{}, fmt.Errorf("%w: %q is already signing in", ErrBadRequest, account)
		}
	}
	m.agyLoginMu.Unlock()
	if provider == "qwen" {
		return m.startQwenSignin(p, account)
	}
	var env map[string]string
	hold := func() {}
	args := []string{"login", "--no-browser"}
	switch provider {
	case "agy":
		if env, hold, err = m.agyEnv(ctx, account, true); err != nil {
			return AgyLogin{}, err
		}
	case "claude":
		args = []string{"auth", "login"}
		if !own {
			env = map[string]string{"CLAUDE_SECURESTORAGE_CONFIG_DIR": m.signinDir(provider, account)}
		}
	case "codex":
		args = []string{"login", "--device-auth"}
		if !own {
			dir := m.signinDir(provider, account)
			if err := linkShared(m.sharedCodexHome(), dir); err != nil {
				return AgyLogin{}, err
			}
			env = map[string]string{"CODEX_HOME": dir, "CODEX_SQLITE_HOME": m.sharedCodexHome()}
		}
	}
	if provider != "agy" && !own {
		dir := m.signinDir(provider, account)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return AgyLogin{}, err
		}
		hold = func() {
			if !m.isCoveySignin(provider, account) {
				_ = os.RemoveAll(dir) // nothing signed in: leave no empty sign-in behind
			}
		}
	}
	runCtx, stop := context.WithTimeout(context.Background(), agyLoginTimeout)
	home := envValue(m.Launcher.environ(), "HOME")
	cmd, err := m.Launcher.command(runCtx, Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: withEnv(p.Env, env)}, home, args...)
	if err != nil {
		stop()
		hold()
		return AgyLogin{}, err
	}
	// The URL and code go through Covey's screen, which may be on another device.
	cmd.Env = withoutEnv(cmd.Env, "DISPLAY", "WAYLAND_DISPLAY", "BROWSER")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stop()
		hold()
		return AgyLogin{}, err
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		stop()
		hold()
		return AgyLogin{}, err
	}
	r := &agyLoginRun{AgyLogin: AgyLogin{ID: newID(), Provider: provider, Account: account, NeedsCode: provider != "codex"},
		stdin: stdin, out: &tailBuffer{max: 16 << 10}, done: make(chan struct{}), hold: hold, stop: stop}
	urlCh := make(chan [2]string, 1)
	read := make(chan struct{})
	go func() {
		defer close(read)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		sent := false
		url := ""
		for sc.Scan() {
			line := sc.Text()
			_, _ = r.out.Write([]byte(line + "\n"))
			if sent {
				continue
			}
			plain := ansiRE.ReplaceAllString(oscRE.ReplaceAllString(line, ""), "")
			re := loginURLRE
			if provider == "agy" {
				re = agyURLRE
			}
			if u := re.FindString(plain); u != "" && url == "" {
				url = u
			}
			switch {
			case url != "" && provider != "codex":
				sent = true
				urlCh <- [2]string{url, ""}
			case url != "" && deviceRE.MatchString(plain):
				sent = true
				urlCh <- [2]string{url, deviceRE.FindString(plain)}
			}
		}
	}()
	go func() {
		r.err = cmd.Wait()
		_ = pw.Close()
		<-read // the last lines may hold the link or the reason it failed
		stop()
		hold()
		close(r.done)
		m.notifyActivity()
		// A sign-in nobody finished is forgotten after it ends.
		time.AfterFunc(time.Minute, func() { m.dropAgyLogin(r.ID) })
	}()
	select {
	case u := <-urlCh:
		r.URL, r.Code = u[0], u[1]
	case <-r.done:
		select {
		case u := <-urlCh: // a login that ended at once still showed its link
			r.URL, r.Code = u[0], u[1]
		default:
		}
	case <-time.After(30 * time.Second):
	}
	if r.URL == "" {
		_ = killGroup(cmd, true)
		<-r.done
		return AgyLogin{}, loginError(provider, r.out.String(), r.err)
	}
	m.agyLoginMu.Lock()
	if m.agyLogins == nil {
		m.agyLogins = map[string]*agyLoginRun{}
	}
	m.agyLogins[r.ID] = r
	m.agyLoginMu.Unlock()
	m.notifyActivity()
	return r.AgyLogin, nil
}

// FinishAgyLogin sends the code Google showed and waits for agy to store the sign-in.
func (m *Manager) FinishAgyLogin(ctx context.Context, id, code string) (Account, error) {
	code = strings.TrimSpace(code)
	m.agyLoginMu.Lock()
	r := m.agyLogins[id]
	m.agyLoginMu.Unlock()
	if r == nil {
		return Account{}, fmt.Errorf("%w: this sign-in has ended; start it again", ErrBadRequest)
	}
	if r.NeedsCode && (code == "" || strings.ContainsAny(code, "\r\n")) {
		return Account{}, fmt.Errorf("%w: paste the code (or the whole address) the sign-in page showed", ErrBadRequest)
	}
	select {
	case <-r.done:
		m.dropAgyLogin(id)
		if r.err == nil && m.signedIn(r.Provider, r.Account) {
			break // Codex finished on its own
		}
		return Account{}, loginError(r.Provider, r.out.String(), r.err)
	default:
		if r.NeedsCode {
			if _, err := io.WriteString(r.stdin, code+"\n"); err != nil {
				return Account{}, fmt.Errorf("the sign-in stopped waiting for the code: %w", err)
			}
		}
	}
	select {
	case <-r.done:
	case <-time.After(60 * time.Second):
		r.stop()
		<-r.done
	case <-ctx.Done():
		return Account{}, ctx.Err()
	}
	m.dropAgyLogin(id)
	if r.err != nil || !m.signedIn(r.Provider, r.Account) {
		return Account{}, loginError(r.Provider, r.out.String(), r.err)
	}
	m.forgetQuota(r.Provider, r.Account)
	if r.Account != "" && m.onHubPolicy() {
		// Hand the new seat to the Hub right away so the Hub owns it and this device borrows it.
		hctx, cancel := context.WithTimeout(ctx, lendTakeWait)
		rc, held, moveErr := m.handoverToHub(hctx, r.Provider, r.Account, m.hubID())
		cancel()
		if held.Local != "" && moveErr == nil {
			for _, a := range m.accountList(ctx) {
				if a.Provider == r.Provider && a.Account == held.Local {
					return a, nil
				}
			}
		}
		if moveErr == nil {
			name := firstNonEmpty(rc.Name, r.Account)
			return Account{
				Provider: r.Provider,
				Account:  name,
				Name:     r.Provider + " · " + name,
				Covey:    true,
				LentTo:   m.deviceName(m.hubID()),
			}, nil
		}
		line, _ := json.Marshal(map[string]any{"seat_handover_error": moveErr.Error(), "provider": r.Provider, "account": r.Account})
		fmt.Fprintln(os.Stderr, string(line))
	}
	for _, a := range m.accountList(ctx) {
		if a.Provider == r.Provider && a.Account == r.Account {
			return a, nil
		}
	}
	return Account{Provider: r.Provider, Account: r.Account, Name: r.Provider + " · " + r.Account, Covey: true}, nil
}

// signedIn reports whether a sign-in has its credentials: one Covey holds, or the device's own
// (empty account), whose CLI keeps them in its own folder.
func (m *Manager) signedIn(provider, account string) bool {
	if account != "" {
		return m.isCoveySignin(provider, account)
	}
	var file string
	switch provider {
	case "qwen":
		return qwenLoanFile(m.defaultLoanDir("qwen")) != ""
	case "codex":
		file = filepath.Join(m.sharedCodexHome(), "auth.json")
	case "claude":
		file = filepath.Join(m.home(), ".claude", ".credentials.json")
	default:
		return false
	}
	st, err := os.Stat(file)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

// forgetQuota drops an account's cached limits so the next read asks its CLI again (after a
// new sign-in, the old readout is the failed one).
func (m *Manager) forgetQuota(provider, account string) {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	delete(m.quotaChecked, accountKey(provider, account))
	if account == "" {
		delete(m.quotaChecked, provider)
	}
}

// CancelAgyLogin stops a sign-in.
func (m *Manager) CancelAgyLogin(id string) {
	m.agyLoginMu.Lock()
	r := m.agyLogins[id]
	m.agyLoginMu.Unlock()
	if r != nil {
		r.stop()
		<-r.done
	}
	m.dropAgyLogin(id)
}

func (m *Manager) hasActiveLogin() bool {
	m.agyLoginMu.Lock()
	defer m.agyLoginMu.Unlock()
	for _, r := range m.agyLogins {
		select {
		case <-r.done:
		default:
			return true
		}
	}
	return false
}

func (m *Manager) dropAgyLogin(id string) {
	m.agyLoginMu.Lock()
	delete(m.agyLogins, id)
	m.agyLoginMu.Unlock()
	m.notifyActivity()
}

// RemoveAgyAccount forgets an Antigravity account Covey signed in.
func (m *Manager) RemoveAgyAccount(account string) error {
	m.lendMu.Lock()
	defer m.lendMu.Unlock()
	if m.leases()[leaseKey("agy", account)].active() {
		return fmt.Errorf("%w: return this Antigravity sign-in first", ErrBusy)
	}
	if !m.isCoveyAgy(account) {
		return fmt.Errorf("%w: %q is not an Antigravity account signed in through Covey", ErrBadRequest, account)
	}
	m.keyringMu.Lock()
	defer m.keyringMu.Unlock()
	if k := m.keyrings[account]; k != nil {
		k.mu.Lock()
		busy := k.refs > 0
		k.mu.Unlock()
		if busy {
			return fmt.Errorf("%w: a chat or check is using %q; stop it first", ErrBadRequest, account)
		}
		k.close()
		delete(m.keyrings, account)
	}
	return os.Remove(filepath.Join(m.State, "agentchat", "agy-keyrings", account+".json"))
}

// loginError explains why a sign-in did not finish.
func loginError(provider, out string, err error) error {
	if provider == "agy" {
		return agyLoginError(out, err)
	}
	if provider == "qwen" && err != nil {
		return err // says why; the output is only the log of its local server
	}
	text := strings.TrimSpace(ansiRE.ReplaceAllString(oscRE.ReplaceAllString(out, ""), ""))
	switch {
	case text != "":
		return fmt.Errorf("%s login: %s", provider, lastLines(text, 3))
	case err != nil:
		return fmt.Errorf("%s login: %w", provider, err)
	}
	return fmt.Errorf("%s login ended without storing a sign-in", provider)
}

// agyLoginError explains why agy login did not finish.
func agyLoginError(out string, err error) error {
	text := strings.TrimSpace(ansiRE.ReplaceAllString(out, ""))
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		// Drop agy's glog lines ("I1211 04:56:54.282408 …").
		if len(l) > 5 && strings.ContainsRune("IWEF", rune(l[0])) && l[1] >= '0' && l[1] <= '9' {
			continue
		}
		keep = append(keep, l)
	}
	text = strings.TrimSpace(strings.Join(keep, "\n"))
	switch {
	case strings.Contains(text, `unexpected argument "login"`) || strings.Contains(text, "unknown flag: --no-browser"):
		return errors.New("this agy cannot sign in from Covey (no `agy login --no-browser`); update it with `agy update`")
	case text != "":
		lines := strings.Split(text, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "Error: "); ok {
				return errors.New("agy login: " + msg)
			}
		}
		return errors.New("agy login: " + lastLines(text, 3))
	case err != nil:
		return fmt.Errorf("agy login: %w", err)
	}
	return errors.New("agy login ended without storing a sign-in")
}

func withoutEnv(env []string, names ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, n := range names {
			drop = drop || k == n
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
