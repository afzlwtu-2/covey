// Tests `covey secret` against two real chat managers: writes, reads, file leases and env files on this device, and a paired device's credential read after the owner sends that device's PIN from this device's chat.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"

	"covey/internal/agentchat"
)

// captureStdout runs fn and returns what it wrote to stdout.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	err := fn()
	os.Stdout = old
	_ = w.Close()
	return <-done, err
}

func hubManager(t *testing.T, state string) *agentchat.Manager {
	home := t.TempDir()
	// An agent that exits at once: the chat only has to exist.
	prov := []agentchat.Provider{{ID: "sh", Name: "Shell", Protocol: agentchat.ProtoACP, Command: []string{"true"}}}
	b, _ := json.Marshal(prov)
	_ = os.MkdirAll(filepath.Dir(agentchat.CustomProvidersFile(state)), 0o700)
	if err := os.WriteFile(agentchat.CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	m := agentchat.NewManager(state, &agentchat.Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }})
	m.NoKeeper = true
	return m
}

func postJSON(t *testing.T, h http.Handler, path, peer string, in any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(in)
	r := httptest.NewRequest(http.MethodPost, agentchat.Prefix+path, bytes.NewReader(b))
	if peer != "" {
		r.Header.Set(agentchat.PeerHeader, peer)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code >= 300 {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	return out
}

func TestSecretCommand(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-secret-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)
	local := hubManager(t, state)
	remote := hubManager(t, t.TempDir())
	lh, rh := local.Handler(), remote.Handler()
	// This device is "laptop" to the remote; the remote is "vivo" here.
	local.PeerIDs = func() []string { return []string{"vivo-id"} }
	local.PeerName = func(string) string { return "Vivo" }
	local.PeerJSON = func(ctx context.Context, peer, method, path string, in, out any) error {
		b, _ := json.Marshal(in)
		r := httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set(agentchat.PeerHeader, "laptop-id")
		w := httptest.NewRecorder()
		rh.ServeHTTP(w, r)
		if w.Code >= 300 {
			return &apiError{Status: w.Code, Message: w.Body.String()}
		}
		return json.Unmarshal(w.Body.Bytes(), out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go local.Run(ctx)
	go remote.Run(ctx)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/peer/vivo-id/"); ok {
			r.URL.Path = "/" + rest
			r.Header.Set(agentchat.PeerHeader, "laptop-id")
			rh.ServeHTTP(w, r)
			return
		}
		lh.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	postJSON(t, lh, "/hub/store/setup", "", map[string]string{"pin": "111222"})
	postJSON(t, rh, "/hub/store/setup", "", map[string]string{"pin": "333444"})
	t.Setenv("COVEY_CHAT_ID", "")
	if err := secretCommand(state, []string{"put", "deploy/env", "--kind", "env"}, strings.NewReader("export API_KEY=\"abc\"\n# c\nREGION=eu\n")); err != nil {
		t.Fatal(err)
	}
	if err := secretCommand(state, []string{"put", "ssh-creds/me@192.0.2.1_2222"}, strings.NewReader("pw\n")); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error { return secretCommand(state, []string{"list"}, nil) })
	if err != nil || !strings.Contains(out, "deploy/env") || !strings.Contains(out, "ssh") {
		t.Fatalf("list: %q %v", out, err)
	}
	if _, err := captureStdout(t, func() error { return secretCommand(state, []string{"get", "deploy/env"}, nil) }); err == nil || !strings.Contains(err.Error(), "covey secret shell -- AGENT") {
		t.Fatalf("locked get without a chat: %v", err)
	}
	// A terminal from covey secret shell carries its grant; secret lock ends it.
	grant := postJSON(t, lh, "/hub/store/unlock", "", map[string]any{"pin": "111222", "terminal": true})["ticket"].(string)
	t.Setenv("COVEY_SECRET_GRANT", grant)
	if out, err := captureStdout(t, func() error { return secretCommand(state, []string{"get", "deploy/env"}, nil) }); err != nil || !strings.Contains(out, "API_KEY") {
		t.Fatalf("get in an unlocked terminal: %q %v", out, err)
	}
	if err := secretCommand(state, []string{"lock"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := captureStdout(t, func() error { return secretCommand(state, []string{"get", "deploy/env"}, nil) }); err == nil || !strings.Contains(err.Error(), "unlock has ended") {
		t.Fatalf("get after the terminal locked: %v", err)
	}
	t.Setenv("COVEY_SECRET_GRANT", "")
	// Without a terminal to type the PIN on, shell refuses.
	if term.IsTerminal(int(os.Stdin.Fd())) {
		t.Log("stdin is a terminal: shell would ask for a PIN, not checked")
	} else if code := (&secretClient{state: state}).shell(0, nil); code != 2 {
		t.Fatalf("shell without a terminal: %d", code)
	}
	postJSON(t, lh, "/hub/store/unlock", "", map[string]any{"pin": "111222", "minutes": 5})
	out, err = captureStdout(t, func() error { return secretCommand(state, []string{"get", "deploy/env"}, nil) })
	if err != nil || !strings.Contains(out, "API_KEY") {
		t.Fatalf("get: %q %v", out, err)
	}
	if env := parseEnvFile([]byte(out)); len(env) != 2 || env[0] != "API_KEY=abc" || env[1] != "REGION=eu" {
		t.Fatalf("env file: %v", env)
	}
	out, err = captureStdout(t, func() error { return secretCommand(state, []string{"file", "deploy/env", "--minutes", "1"}, nil) })
	p := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(p, filepath.Join(state, "secret-files")) {
		t.Fatalf("file: %q %v", out, err)
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("lease file: %v", err)
	}
	// A credential on the paired device: the chat here asks for that device's PIN.
	postJSON(t, rh, "/hub/secrets/item", "", map[string]any{"entry": hubEntry("cf/token"), "value": []byte("CF")})
	info, err := local.Create(agentchat.CreateRequest{Provider: "sh", Cwd: os.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVEY_CHAT_ID", info.ID)
	go func() {
		for i := 0; i < 200; i++ {
			s, _ := local.Get(info.ID)
			if w := s.Info().SecretWait; w != nil && w.Device == "vivo-id" && w.DeviceName == "Vivo" {
				// The owner types Vivo's PIN into the prompt in this chat.
				postJSON(t, lh, "/hub/store/unlock", "", map[string]any{"pin": "333444", "chat": info.ID, "device": "vivo-id"})
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()
	out, err = captureStdout(t, func() error {
		return secretCommand(state, []string{"get", "cf/token", "--device", "vivo", "--wait", "10"}, nil)
	})
	if err != nil || out != "CF" {
		t.Fatalf("remote get: %q %v", out, err)
	}
	// The grant there is this chat's: a second read needs no PIN.
	out, err = captureStdout(t, func() error {
		return secretCommand(state, []string{"get", "cf/token", "--device", "Vivo", "--wait", "0"}, nil)
	})
	if err != nil || out != "CF" {
		t.Fatalf("second remote get: %q %v", out, err)
	}
}

func hubEntry(name string) map[string]any { return map[string]any{"name": name, "kind": "token"} }

func TestSSHPassword(t *testing.T) {
	for in, want := range map[string]string{"pw\n": "pw", "user: x\npassword: p2\n": "p2", "pass=p3": "pass=p3", "x\npass=p4": "p4", "a\nb": "a"} {
		if got := sshPassword([]byte(in)); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func captureStderr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	err = fn()
	_ = w.Close()
	os.Stderr = old
	b, _ := io.ReadAll(r)
	_ = r.Close()
	return string(b), err
}

func TestSecretWaitPrintsStderrAndCredentialCheckReportsOutcome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := shortState(t)
	m := hubManager(t, state)
	m.OnAttention = func(agentchat.Attention) {}
	lh := m.Handler()
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: lh}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	postJSON(t, lh, "/hub/store/setup", "", map[string]string{"pin": "111222"})
	postJSON(t, lh, "/hub/secrets/item", "", map[string]any{"entry": hubEntry("svc/tok"), "value": []byte("SECRET")})
	info, err := m.Create(agentchat.CreateRequest{Provider: "sh", Cwd: os.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVEY_CHAT_ID", info.ID)

	stderr, err := captureStderr(t, func() error {
		return secretCommand(state, []string{"get", "svc/tok", "--wait", "1"}, nil)
	})
	if err == nil {
		t.Fatal("expected locked error on timeout")
	}
	if !strings.Contains(stderr, "Hub locked, asking the owner for the PIN in Covey") {
		t.Fatalf("expected stderr notice while waiting, got %q", stderr)
	}

	// credential_check(wait=1) returns structured outcome instead of matching wait=0.
	env := &mcpEnv{state: state, chat: info.ID}
	got, err := toolCredentialCheck(context.Background(), env, map[string]any{"names": []any{"svc/tok"}, "wait": 1})
	if err != nil {
		t.Fatal(err)
	}
	res := got.(map[string]any)
	if res["wait_outcome"] != "timed_out" || res["prompt_shown"] != true || res["prompt_pending"] != true {
		t.Fatalf("unexpected credential_check wait outcome: %+v", res)
	}
	if msg, _ := res["wait_message"].(string); !strings.Contains(msg, "PIN prompt was shown") {
		t.Fatalf("expected wait_message explaining prompt, got %+v", res)
	}

	// A name the Hub does not have is missing, not locked: with wait the owner is asked for it.
	got, err = toolCredentialCheck(context.Background(), env, map[string]any{"names": []any{"ssh-creds/a@b"}})
	if err != nil {
		t.Fatal(err)
	}
	res = got.(map[string]any)
	if hint, _ := res["missing_hint"].(string); !strings.Contains(hint, "not the same as locked") || !strings.Contains(hint, "with wait") || res["unlock"] != nil {
		t.Fatalf("missing: %+v", res)
	}
	if got, err = toolCredentialCheck(context.Background(), env, map[string]any{"names": []any{"ssh-creds/a@b"}, "wait": 1}); err != nil {
		t.Fatal(err)
	}
	if hint, _ := got.(map[string]any)["missing_hint"].(string); !strings.Contains(hint, "asked for ssh-creds/a@b") {
		t.Fatalf("missing with wait: %+v", got)
	}
	if s, _ := m.Get(info.ID); s.Info().SecretWait == nil || !s.Info().SecretWait.Add {
		t.Fatal("the chat shows no field for the missing credential")
	}
	if _, err = toolCredentialRun(context.Background(), env, map[string]any{"name": "ssh-creds/a@b", "argv": []any{"true"}, "wait": 0}); err == nil || !strings.Contains(err.Error(), "credential_check with wait") {
		t.Fatal(err)
	}

	// Unlocking for this chat keeps it open until Covey agent restart and reports unlock_until.
	postJSON(t, lh, "/sessions/"+info.ID+"/credentials", "", map[string]any{"pin": "111222"})
	got, err = toolCredentialCheck(context.Background(), env, map[string]any{"names": []any{"svc/tok"}})
	if err != nil {
		t.Fatal(err)
	}
	res = got.(map[string]any)
	if res["ready"] != true || res["unlock_scope"] != "chat" || res["unlock_until"] != "until_agent_restart" {
		t.Fatalf("expected persistent chat unlock details: %+v", res)
	}
}
