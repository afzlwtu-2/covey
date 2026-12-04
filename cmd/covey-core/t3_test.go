package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
)

// fakeT3 stands in for `t3 serve`: it records what it receives and echoes WebSocket text.
func fakeT3(t *testing.T, baseDir, token string) (gotAuth chan string, gotPath chan string) {
	t.Helper()
	gotAuth, gotPath = make(chan string, 16), make(chan string, 16)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		gotAuth <- r.Header.Get("Authorization")
		gotPath <- r.URL.RequestURI()
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, append([]byte("echo:"), b...))
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		gotAuth <- r.Header.Get("Authorization")
		gotPath <- r.URL.RequestURI()
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte("t3 ok"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	if err := os.MkdirAll(filepath.Join(baseDir, "userdata"), 0o700); err != nil {
		t.Fatal(err)
	}
	rt, _ := json.Marshal(map[string]any{"version": 1, "host": "127.0.0.1", "port": port})
	if err := os.WriteFile(filepath.Join(baseDir, "userdata", "server-runtime.json"), rt, 0o600); err != nil {
		t.Fatal(err)
	}
	return gotAuth, gotPath
}

func TestT3OverCoveyGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hs, host, hostDir := openTestDevice(t, "host")
	cs, phone, phoneDir := openTestDevice(t, "phone")
	for _, r := range []struct {
		s  *storage.Store
		id string
	}{{hs, phone.ID}, {cs, host.ID}} {
		if _, err := r.s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", r.id, "fixture", "paired"); err != nil {
			t.Fatal(err)
		}
	}

	// Host: T3 set up (token file + runtime port), served by its Covey agent API.
	t3Base := filepath.Join(t.TempDir(), "t3home")
	const bearer = "host-bearer-token-0123456789"
	gotAuth, gotPath := fakeT3(t, t3Base, bearer)
	if err := writePrivate(filepath.Join(t3Dir(hostDir), "token"), []byte(bearer+"\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.SaveT3Settings(ctx, storage.T3Settings{Enabled: true, Share: false, BaseDir: t3Base}); err != nil {
		t.Fatal(err)
	}
	agentLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(hs, host, &filesproviders.Registry{})
	srv.StateDir = hostDir
	srv.T3 = func(ctx context.Context) (server.T3Endpoint, bool) {
		ep, cfg, err := t3Local(ctx, hostDir, hs)
		return ep, err == nil && cfg.Share
	}
	go func() { _ = srv.Serve(ctx, agentLn) }()

	// Phone: gateway dialing the host agent directly with mTLS.
	dial := func(ctx context.Context, peer string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp4", agentLn.Addr().String())
		if err != nil {
			return nil, err
		}
		c := tls.Client(raw, phone.ClientTLS(peer))
		return c, c.HandshakeContext(ctx)
	}
	go func() {
		_ = runT3Gateway(ctx, phoneDir, cs, dial, &notifier{s: cs, dial: dial, stateDir: phoneDir}, nil)
	}()
	var gi t3GatewayInfo
	waitFor(t, "gateway", 5*time.Second, func() bool {
		gi, err = readGatewayInfo(phoneDir)
		return err == nil
	})
	get := func(path, token string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(gi.URL, "/")+path, nil)
		if token != "" {
			req.Header.Set("X-Covey-Gateway", token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]string
		_ = json.NewDecoder(res.Body).Decode(&body)
		return res.StatusCode, body["code"]
	}
	hostPath := "/d/" + host.ID + "/"

	if code, _ := get(hostPath, ""); code != 401 {
		t.Fatalf("gateway without token: %d", code)
	}
	if code, c := get(hostPath, gi.Token); code != 403 || c != "agents_not_shared" {
		t.Fatalf("unshared host: %d %s", code, c)
	}
	if _, err := hs.SaveT3Settings(ctx, storage.T3Settings{Enabled: true, Share: true, BaseDir: t3Base}); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(hostPath+"api/x?y=1", gi.Token); code != 200 {
		t.Fatalf("shared host over the gateway: %d", code)
	}
	if a := <-gotAuth; a != "Bearer "+bearer {
		t.Fatalf("host did not inject its bearer: %q", a)
	}
	if p := <-gotPath; p != "/api/x?y=1" {
		t.Fatalf("path not rewritten: %q", p)
	}

	// WebSocket through gateway → host agent (mTLS) → T3.
	wsURL := "ws" + strings.TrimPrefix(strings.TrimSuffix(gi.URL, "/"), "http") + hostPath + "ws?wsTicket=abc"
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"X-Covey-Gateway": {gi.Token}}})
	if err != nil {
		t.Fatalf("websocket through the gateway: %v", err)
	}
	<-gotAuth
	if p := <-gotPath; p != "/ws?wsTicket=abc" {
		t.Fatalf("ws path: %q", p)
	}
	for i := 0; i < 3; i++ {
		msg := "hello " + strconv.Itoa(i)
		if err := c.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		_, b, err := c.Read(ctx)
		if err != nil || string(b) != "echo:"+msg {
			t.Fatalf("echo %d: %q %v", i, b, err)
		}
	}
	// The stream outlives the agent server's 15 s read timeout.
	time.Sleep(16 * time.Second)
	if err := c.Write(ctx, websocket.MessageText, []byte("late")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := c.Read(ctx); err != nil || string(b) != "echo:late" {
		t.Fatalf("long-lived stream: %q %v", b, err)
	}

	// Revoking the phone ends its open stream within seconds.
	if _, err := hs.DB.Exec("UPDATE peers SET status='revoked' WHERE id=?", phone.ID); err != nil {
		t.Fatal(err)
	}
	rctx, rcancel := context.WithTimeout(ctx, 6*time.Second)
	defer rcancel()
	if _, _, err := c.Read(rctx); err == nil || rctx.Err() != nil {
		t.Fatalf("stream survived revocation: %v", err)
	}
	c.CloseNow()
	if code, c := get(hostPath, gi.Token); code != 403 {
		t.Fatalf("revoked phone still reaches agents: %d %s", code, c)
	}

	// Local route: this device's own T3.
	if code, c := get("/d/local/", gi.Token); code != 404 || c != "agents_unavailable" {
		t.Fatalf("local without setup: %d %s", code, c)
	}
	_ = fmt.Sprint
}

// A gateway file left by an agent that is gone names a dead port and token; the Agents tab must
// hear that the agent is not running instead of probing every host through it.
func TestGatewayInfoFromAStoppedAgentIsRefused(t *testing.T) {
	state := t.TempDir()
	write := func(pid int) {
		b, _ := json.Marshal(t3GatewayInfo{URL: "http://127.0.0.1:1/", Token: "t", PID: pid})
		if err := writePrivate(filepath.Join(t3Dir(state), "gateway.json"), b); err != nil {
			t.Fatal(err)
		}
	}
	write(os.Getpid())
	if gi, err := readGatewayInfo(state); err != nil || gi.Token != "t" {
		t.Fatalf("live agent: %+v %v", gi, err)
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skip("no true binary:", err)
	}
	write(cmd.Process.Pid)
	if _, err := readGatewayInfo(state); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("stopped agent: %v", err)
	}
}
