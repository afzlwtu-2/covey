// Antigravity sign-ins held by Covey: `agy login --no-browser` runs against a new account's private keyring, Covey shows its Google URL and passes back the pasted code, so several agy accounts work without aisw or a system keyring (Termux has none).
package agentchat

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// AgyLogin is a sign-in in progress.
type AgyLogin struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	URL     string `json:"url"` // open it, sign in, and send back the code Google shows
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

var agyURLRE = regexp.MustCompile(`https://accounts\.google\.com/\S+`)

// StartAgyLogin starts signing account in to Antigravity in its own keyring and returns the
// URL to open.
func (m *Manager) StartAgyLogin(ctx context.Context, account string) (AgyLogin, error) {
	if !loginNameRE.MatchString(account) {
		return AgyLogin{}, fmt.Errorf("%w: an account name is up to 48 letters, digits and . _ @ -", ErrBadRequest)
	}
	p, err := m.provider("agy")
	if err != nil {
		return AgyLogin{}, err
	}
	if _, err := os.Stat(filepath.Join(m.aiswAgyDir(account), "keyring-secret.json")); err == nil {
		return AgyLogin{}, fmt.Errorf("%w: aisw already has an Antigravity profile %q; pick another name", ErrBadRequest, account)
	}
	m.agyLoginMu.Lock()
	for _, r := range m.agyLogins {
		if r.Account == account {
			m.agyLoginMu.Unlock()
			return AgyLogin{}, fmt.Errorf("%w: %q is already signing in", ErrBadRequest, account)
		}
	}
	m.agyLoginMu.Unlock()
	env, hold, err := m.agyEnv(ctx, account, true)
	if err != nil {
		return AgyLogin{}, err
	}
	runCtx, stop := context.WithTimeout(context.Background(), agyLoginTimeout)
	home := envValue(m.Launcher.environ(), "HOME")
	cmd, err := m.Launcher.command(runCtx, Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: withEnv(p.Env, env)}, home, "login", "--no-browser")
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
	r := &agyLoginRun{AgyLogin: AgyLogin{ID: newID(), Account: account}, stdin: stdin, out: &tailBuffer{max: 16 << 10},
		done: make(chan struct{}), hold: hold, stop: stop}
	urlCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		sent := false
		for sc.Scan() {
			line := sc.Text()
			_, _ = r.out.Write([]byte(line + "\n"))
			if u := agyURLRE.FindString(line); u != "" && !sent {
				sent = true
				urlCh <- u
			}
		}
	}()
	go func() {
		r.err = cmd.Wait()
		_ = pw.Close()
		stop()
		hold()
		close(r.done)
		// A sign-in nobody finished is forgotten after it ends.
		time.AfterFunc(time.Minute, func() { m.dropAgyLogin(r.ID) })
	}()
	select {
	case r.URL = <-urlCh:
	case <-r.done:
	case <-time.After(30 * time.Second):
	}
	if r.URL == "" {
		_ = killGroup(cmd, true)
		<-r.done
		return AgyLogin{}, agyLoginError(r.out.String(), r.err)
	}
	m.agyLoginMu.Lock()
	if m.agyLogins == nil {
		m.agyLogins = map[string]*agyLoginRun{}
	}
	m.agyLogins[r.ID] = r
	m.agyLoginMu.Unlock()
	return r.AgyLogin, nil
}

// FinishAgyLogin sends the code Google showed and waits for agy to store the sign-in.
func (m *Manager) FinishAgyLogin(ctx context.Context, id, code string) (Account, error) {
	code = strings.TrimSpace(code)
	if code == "" || strings.ContainsAny(code, "\r\n") {
		return Account{}, fmt.Errorf("%w: paste the code (or the whole address) Google showed", ErrBadRequest)
	}
	m.agyLoginMu.Lock()
	r := m.agyLogins[id]
	m.agyLoginMu.Unlock()
	if r == nil {
		return Account{}, fmt.Errorf("%w: this sign-in has ended; start it again", ErrBadRequest)
	}
	select {
	case <-r.done:
		m.dropAgyLogin(id)
		return Account{}, agyLoginError(r.out.String(), r.err)
	default:
	}
	if _, err := io.WriteString(r.stdin, code+"\n"); err != nil {
		return Account{}, fmt.Errorf("agy stopped waiting for the code: %w", err)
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
	if r.err != nil || !m.isCoveyAgy(r.Account) {
		return Account{}, agyLoginError(r.out.String(), r.err)
	}
	m.forgetAisw()
	for _, a := range m.accountList(ctx) {
		if a.Provider == "agy" && a.Account == r.Account {
			return a, nil
		}
	}
	return Account{Provider: "agy", Account: r.Account, Name: "Antigravity · " + r.Account, Covey: true}, nil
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

func (m *Manager) dropAgyLogin(id string) {
	m.agyLoginMu.Lock()
	defer m.agyLoginMu.Unlock()
	delete(m.agyLogins, id)
}

// RemoveAgyAccount forgets an Antigravity account Covey signed in.
func (m *Manager) RemoveAgyAccount(account string) error {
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
