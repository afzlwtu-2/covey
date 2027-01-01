// Signing a Qwen Code account in from Covey's screen: Qwen Code has no login command, so its own local server (`qwen serve`) runs the sign-in in a folder of its own, closed to other programs by a token, and only a finished sign-in replaces an account's credentials.
package agentchat

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var (
	qwenServeRE = regexp.MustCompile(`http://127\.0\.0\.1:\d+`)
	// qwenSigninPoll is how often the server is asked whether the owner finished.
	qwenSigninPoll = time.Second
)

// qwenFlow is a sign-in as Qwen Code's server reports it.
type qwenFlow struct {
	ID         string `json:"id"`
	Status     string `json:"status"` // waiting, ready, error; anything else did not work either
	URL        string `json:"authorizationUrl"`
	ErrorCode  string `json:"errorCode"`
	ErrorStage string `json:"errorStage"`
}

func (f qwenFlow) problem() error {
	switch f.Status {
	case "waiting", "ready":
		return nil
	case "purchase-required":
		return errors.New("this Qwen account has no plan for Qwen Code yet: choose one at chat.qwen.ai, then sign in again")
	}
	switch f.ErrorCode {
	case "access_denied":
		return errors.New("the sign-in was declined on the Qwen page")
	case "expired_token":
		return errors.New("the one-time code expired; start again")
	case "network_error", "request_timeout", "server_error", "temporarily_unavailable":
		return errors.New("Qwen could not be reached; check the internet connection and try again")
	case "rate_limited":
		return errors.New("Qwen takes no more sign-ins from here for now; try again later")
	case "":
		return errors.New("the Qwen sign-in did not work")
	}
	return fmt.Errorf("the Qwen sign-in did not work (%s)", f.ErrorCode)
}

// qwenServer talks to one running `qwen serve`.
type qwenServer struct {
	base, token string
	http        *http.Client
}

func (q qwenServer) flow(ctx context.Context, method, path string) (qwenFlow, error) {
	var f qwenFlow
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, q.base+"/auth/subscription/flows"+path, nil)
	if err != nil {
		return f, err
	}
	req.Header.Set("Authorization", "Bearer "+q.token)
	res, err := q.http.Do(req)
	if err != nil {
		return f, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return f, errors.New("this Qwen Code cannot sign in from Covey, update it (or the sign-in expired)")
	}
	if res.StatusCode >= 300 {
		return f, fmt.Errorf("Qwen Code answered %s", res.Status)
	}
	return f, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&f)
}

// startQwenSignin signs account in (empty: the device's own ~/.qwen). StartSignin has checked
// that it may.
func (m *Manager) startQwenSignin(p Provider, account string) (AgyLogin, error) {
	if auth := qwenAuthSetting(m.defaultLoanDir("qwen")); account == "" && auth != "" && auth != "qwen-oauth" && auth != "qwen-subscription" {
		return AgyLogin{}, fmt.Errorf("%w: this device's own Qwen Code runs on an API key; add a profile for a Qwen account instead", ErrBadRequest)
	}
	if err := os.MkdirAll(filepath.Join(m.State, "agentchat"), 0o700); err != nil {
		return AgyLogin{}, err
	}
	// Starting a sign-in already rewrites the credentials file: an unfinished one must not
	// touch the account's folder.
	stage, err := os.MkdirTemp(filepath.Join(m.State, "agentchat"), "qwen-signin-*")
	if err != nil {
		return AgyLogin{}, err
	}
	token := rand.Text()
	runCtx, stop := context.WithTimeout(context.Background(), agyLoginTimeout)
	give := func(err error) (AgyLogin, error) {
		stop()
		_ = os.RemoveAll(stage)
		return AgyLogin{}, err
	}
	// Without the token every program on the device could use the server, which runs commands.
	env := withEnv(p.Env, map[string]string{"QWEN_HOME": stage, "QWEN_SERVER_TOKEN": token})
	cmd, err := m.Launcher.command(runCtx, Provider{ID: p.ID, Name: p.Name, Command: p.Command[:1], Env: env}, stage,
		"serve", "--port", "0", "--hostname", "127.0.0.1", "--require-auth")
	if err != nil {
		return give(err)
	}
	cmd.Env = withoutEnv(cmd.Env, "DISPLAY", "WAYLAND_DISPLAY", "BROWSER")
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return give(err)
	}
	r := &agyLoginRun{AgyLogin: AgyLogin{ID: newID(), Provider: "qwen", Account: account},
		out: &tailBuffer{max: 16 << 10}, done: make(chan struct{}), hold: func() {}, stop: stop}
	address := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		found := false
		for sc.Scan() {
			_, _ = r.out.Write(append(sc.Bytes(), '\n'))
			if u := qwenServeRE.FindString(sc.Text()); u != "" && !found {
				found = true
				address <- u
			}
		}
		_, _ = io.Copy(io.Discard, pr) // an overlong line must not block the server
	}()
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = pw.Close()
		close(exited)
	}()
	shown := make(chan qwenFlow, 1)
	go func() {
		err := m.runQwenSignin(runCtx, r, stage, token, address, exited, shown)
		if err != nil && runCtx.Err() != nil {
			err = errors.New("the sign-in was not finished in time; start it again")
		}
		r.err = err
		stop() // the server has done its part
		<-exited
		_ = os.RemoveAll(stage)
		close(r.done)
		m.notifyActivity()
		time.AfterFunc(time.Minute, func() { m.dropAgyLogin(r.ID) })
	}()
	select {
	case f := <-shown:
		r.URL = f.URL
		if u, err := url.Parse(f.URL); err == nil {
			r.Code = u.Query().Get("user_code")
		}
	case <-r.done:
		return AgyLogin{}, loginError("qwen", r.out.String(), r.err)
	case <-time.After(45 * time.Second):
		stop()
		<-r.done
		return AgyLogin{}, errors.New("Qwen Code did not show a sign-in page; try again")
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

// runQwenSignin drives the server through one sign-in and keeps the credentials of a finished one.
func (m *Manager) runQwenSignin(ctx context.Context, r *agyLoginRun, stage, token string, address <-chan string, exited <-chan struct{}, shown chan<- qwenFlow) error {
	q := qwenServer{token: token, http: &http.Client{Transport: &http.Transport{}}} // never through a proxy
	defer q.http.CloseIdleConnections()
	ended := func() error {
		if text := lastLines(r.out.String(), 2); text != "" {
			return fmt.Errorf("Qwen Code stopped: %s", text)
		}
		return errors.New("Qwen Code stopped before the sign-in was finished")
	}
	select {
	case q.base = <-address:
	case <-exited:
		return ended()
	case <-ctx.Done():
		return ctx.Err()
	}
	f, err := q.flow(ctx, http.MethodPost, "?paywallScene=cli")
	if err != nil {
		return err
	}
	id, told, failed := f.ID, false, 0
	for {
		if f.URL != "" && !told {
			if u, err := url.Parse(f.URL); err != nil || u.Scheme != "https" || u.Host == "" {
				return errors.New("Qwen Code gave no usable sign-in page")
			}
			told = true
			shown <- f
		}
		if err := f.problem(); err != nil {
			return err
		}
		if f.Status == "ready" {
			return m.keepQwenSignin(stage, r.Account)
		}
		select {
		case <-time.After(qwenSigninPoll):
		case <-exited:
			return ended()
		case <-ctx.Done():
			return ctx.Err()
		}
		next, err := q.flow(ctx, http.MethodGet, "/"+url.PathEscape(id))
		if err != nil {
			if failed++; failed >= 5 {
				return err
			}
			continue
		}
		f, failed = next, 0
	}
}

// keepQwenSignin moves the finished sign-in from stage to the account's folder.
func (m *Manager) keepQwenSignin(stage, account string) error {
	data, err := readLoanCredential(filepath.Join(stage, qwenSubscriptionFile))
	if err != nil || !validLoanCredential("qwen", qwenSubscriptionFile, data) {
		return errors.New("Qwen Code said the sign-in worked but stored none; update Qwen Code and try again")
	}
	dir := m.defaultLoanDir("qwen")
	if account != "" {
		dir = m.signinDir("qwen", account)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, qwenSubscriptionFile), data); err != nil {
		return err
	}
	if err := m.initializeQwenLoan(dir, qwenSubscriptionFile); err != nil {
		return err
	}
	clear := m.State + "\x00qwen"
	defaultSigninMu.Lock()
	delete(defaultSigninCache, clear)
	defaultSigninMu.Unlock()
	return nil
}
