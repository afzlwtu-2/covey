// Tests the operate routes: a chat device presenting the operating device's grant reaches its browser and localhost ports and exposes its own ports there, only within the grant's scopes, peer and lifetime.
package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/opgrant"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
)

func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

func TestOperateGrantRoutes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
		t.Helper()
		store, err := storage.Open(filepath.Join(root, name+".db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		if err != nil {
			t.Fatal(err)
		}
		return store, id
	}
	// The phone operates a chat on the laptop; the laptop's MCP reaches back with the grant.
	phone, phoneID := open("phone")
	laptop, laptopID := open("laptop")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	browser, port := echoServer(t), echoServer(t)
	grants := opgrant.Open(t.TempDir())
	var exposed []ExposedPort
	var gotOpts url.Values
	done := make(chan struct{}, 8)
	srv := New(phone, phoneID, &filesproviders.Registry{})
	srv.StateDir = t.TempDir()
	srv.Operate = &OperateHooks{Grants: grants,
		Browser:     func(_ context.Context, opts url.Values) (string, error) { gotOpts = opts; return browser, nil },
		Profiles:    func() any { return []string{"chromium/Default"} },
		BrowserDone: func(url.Values) { done <- struct{}{} },
		Expose: func(_ context.Context, peer string, p, remote int, until time.Time) (int, error) {
			if p == 0 {
				p = 40000 + remote%1000
			}
			exposed = append(exposed, ExposedPort{Peer: peer, Port: p, RemotePort: remote, Until: until.UnixMilli()})
			return p, nil
		},
		Exposed:  func(string) []ExposedPort { return exposed },
		Unexpose: func(string, int) error { exposed = nil; return nil },
	}
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	cand := transport.Candidate{DeviceID: phoneID.ID, Endpoint: listener.Addr().String()}
	toPhone := client.New(laptopID, laptop, provider, cand)
	defer toPhone.Close()

	call := func(method, path, token string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = strings.NewReader(string(b))
		}
		req, _ := http.NewRequestWithContext(ctx, method, "https://"+cand.Endpoint+path, rd)
		req.Header.Set("X-Covey-Version", "1")
		if token != "" {
			req.Header.Set(opgrant.Header, token)
		}
		res, err := toPhone.HTTP.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	tunnel := func(token, target string) (net.Conn, error) {
		return client.DialOperateTunnel(ctx, laptopID, laptop, provider, cand, token, target)
	}
	echo := func(c net.Conn) {
		t.Helper()
		if _, err := c.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("echo: %q %v", buf, err)
		}
	}

	if code, out := call("GET", "/v1/operate", "", nil); code != http.StatusForbidden || out["code"] != "operator_grant_required" {
		t.Fatalf("no token: %d %v", code, out)
	}
	if _, err := tunnel("bogus", "browser"); err == nil {
		t.Fatal("a bogus token opened a tunnel")
	}
	// A token issued to another device does not work for the laptop.
	other, _, err := grants.Issue(strings.Repeat("ab", 32), "chat", opgrant.AllScopes, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := call("GET", "/v1/operate", other, nil); code != http.StatusForbidden {
		t.Fatalf("another device's token: %d", code)
	}
	token, _, err := grants.Issue(laptopID.ID, "chat", []string{opgrant.ScopePorts}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if code, out := call("GET", "/v1/operate", token, nil); code != http.StatusOK || out["scopes"] == nil {
		t.Fatalf("info: %d %v", code, out)
	}
	if _, err := tunnel(token, "browser"); err == nil || !strings.Contains(err.Error(), "operator_scope_off") {
		t.Fatalf("browser without its scope: %v", err)
	}
	_, p, _ := net.SplitHostPort(port)
	c, err := tunnel(token, "port:"+p)
	if err != nil {
		t.Fatal(err)
	}
	echo(c)
	if _, err := tunnel(token, "port:0"); err == nil {
		t.Fatal("port 0 accepted")
	}
	if code, out := call("POST", "/v1/operate/expose", token, map[string]any{"port": 0, "remote_port": 3000}); code != http.StatusOK || out["port"] != float64(40000) {
		t.Fatalf("expose: %d %v", code, out)
	}
	if len(exposed) != 1 || exposed[0].Peer != laptopID.ID || exposed[0].RemotePort != 3000 {
		t.Fatalf("exposed: %+v", exposed)
	}
	if code, _ := call("POST", "/v1/operate/expose", token, map[string]any{"port": 40000, "close": true}); code != http.StatusOK || len(exposed) != 0 {
		t.Fatalf("close: %d %v", code, exposed)
	}

	// With the browser scope the tunnel reaches the browser's endpoint.
	full, _, err := grants.Issue(laptopID.ID, "chat", opgrant.AllScopes, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, err := tunnel(full, "browser")
	if err != nil {
		t.Fatal(err)
	}
	echo(b)

	// The signed-in browser needs the accounts scope, which the owner turns on separately.
	signedIn := "browser?accounts=1&browser=firefox"
	noAccounts, _, _ := grants.Issue(laptopID.ID, "chat", []string{opgrant.ScopeBrowser}, time.Hour)
	if _, err := tunnel(noAccounts, signedIn); err == nil || !strings.Contains(err.Error(), "operator_scope_off") {
		t.Fatalf("signed-in browser without the accounts scope: %v", err)
	}
	if code, out := call("GET", "/v1/operate", noAccounts, nil); code != http.StatusOK || out["browser_profiles"] != nil {
		t.Fatalf("profiles listed without the accounts scope: %v", out)
	}
	if _, out := call("GET", "/v1/operate", full, nil); out["browser_profiles"] == nil {
		t.Fatalf("no profiles with the accounts scope: %v", out)
	}
	sb, err := tunnel(full, signedIn)
	if err != nil {
		t.Fatal(err)
	}
	echo(sb)
	if gotOpts.Get("accounts") != "1" || gotOpts.Get("browser") != "firefox" {
		t.Fatalf("options: %v", gotOpts)
	}
	_ = sb.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("BrowserDone did not run when the tunnel ended")
	}

	// Revoking the grants ends open tunnels and refuses new ones.
	grants.Revoke(laptopID.ID)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(c); err != nil && !strings.Contains(err.Error(), "closed") && !strings.Contains(err.Error(), "EOF") {
		var ne net.Error
		if ok := asNetErr(err, &ne); ok && ne.Timeout() {
			t.Fatal("the tunnel stayed open after the grant was revoked")
		}
	}
	if _, err := tunnel(full, "browser"); err == nil {
		t.Fatal("a revoked token opened a tunnel")
	}
}

func asNetErr(err error, out *net.Error) bool {
	ne, ok := err.(net.Error)
	if ok {
		*out = ne
	}
	return ok
}
