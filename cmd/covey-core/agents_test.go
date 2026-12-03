package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"covey/internal/agents"
	"covey/internal/agents/agenttest"
	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
)

func TestMain(m *testing.M) {
	if os.Getenv(agenttest.EnvVar) == "1" {
		agenttest.Main()
		os.Exit(0)
	}
	// Tests must never reach the developer's real desktop: with receiving switched on,
	// deliverNotification and the tray post to the session bus, and every run filled the
	// notification centre with fixture alerts. Point the bus at nothing for the whole binary.
	os.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/covey-test-bus")
	os.Setenv("DISPLAY", "")
	os.Exit(m.Run())
}

func fakeAgentsManager(t *testing.T, stateDir string, alerts chan agents.Alert) *agents.Manager {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), agenttest.EnvVar+"=1", "HOME="+t.TempDir())
	m, err := agents.NewManager(agents.Options{StateDir: stateDir, Env: func() []string { return env }, DefaultEnabled: true,
		Providers: []agents.Provider{{ID: "fake", Label: "Fake", Command: exe}},
		Alert: func(a agents.Alert) {
			select {
			case alerts <- a:
			default:
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

// The phone's app reaches the laptop's ACP agent host: gateway → mTLS → /v1/agents/ → manager.
func TestAgentsOverCoveyGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	hostAlerts := make(chan agents.Alert, 32)
	hostMgr := fakeAgentsManager(t, hostDir, hostAlerts)
	phoneMgr := fakeAgentsManager(t, phoneDir, make(chan agents.Alert, 32))

	agentLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(hs, host, &filesproviders.Registry{})
	srv.StateDir = hostDir
	srv.Agents = hostMgr.Handler()
	srv.AgentsShared = func(ctx context.Context) bool { return loadAgentsSettings(ctx, hs).Share }
	go func() { _ = srv.Serve(ctx, agentLn) }()

	dial := func(ctx context.Context, peer string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp4", agentLn.Addr().String())
		if err != nil {
			return nil, err
		}
		c := tls.Client(raw, phone.ClientTLS(peer))
		return c, c.HandshakeContext(ctx)
	}
	go func() {
		_ = runT3Gateway(ctx, phoneDir, cs, dial, &notifier{s: cs, dial: dial, stateDir: phoneDir}, phoneMgr.Handler())
	}()
	var gi t3GatewayInfo
	waitFor(t, "gateway", 5*time.Second, func() bool {
		gi, err = readGatewayInfo(phoneDir)
		return err == nil
	})
	base := strings.TrimSuffix(gi.URL, "/")
	call := func(method, path string, body any, token string) (int, map[string]any) {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, _ := http.NewRequestWithContext(ctx, method, base+path, rd)
		if token != "" {
			req.Header.Set("X-Covey-Gateway", token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	hostAPI := "/d/" + host.ID + "/agents/v1"

	if code, _ := call("GET", "/d/local/agents/v1/providers", nil, ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, out := call("GET", "/d/local/agents/v1/providers", nil, gi.Token); code != 200 || len(out["providers"].([]any)) != 1 {
		t.Fatalf("local providers: %d %v", code, out)
	}
	if code, out := call("GET", hostAPI+"/providers", nil, gi.Token); code != 403 || out["code"] != "agents_not_shared" {
		t.Fatalf("unshared host: %d %v", code, out)
	}
	if err := saveAgentsSettings(ctx, hs, agentsSettings{Share: true}); err != nil {
		t.Fatal(err)
	}
	if code, out := call("GET", hostAPI+"/providers", nil, gi.Token); code != 200 || out["providers"].([]any)[0].(map[string]any)["installed"] != true {
		t.Fatalf("shared host providers: %d %v", code, out)
	}
	hosts := agentHosts(ctx, cs, phone, phoneDir)
	if len(hosts) != 2 || !hosts[0].Available || hosts[0].Backend != "acp" || !hosts[1].Available || hosts[1].Device != host.ID || hosts[1].Detail != "1 agent(s) installed" {
		t.Fatalf("hosts: %+v", hosts)
	}

	// A session on the host, driven from the phone.
	code, out := call("POST", hostAPI+"/sessions", map[string]any{"providerId": "fake", "cwd": hostDir, "prompt": "edit it", "mode": "approval-required"}, gi.Token)
	if code != 200 {
		t.Fatalf("create: %d %v", code, out)
	}
	sid := out["id"].(string)
	wsURL := "ws" + strings.TrimPrefix(base, "http") + hostAPI + "/events?session=" + sid
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"X-Covey-Gateway": {gi.Token}}})
	if err != nil {
		t.Fatalf("events through the gateway: %v", err)
	}
	defer c.CloseNow()
	var lastSeq int64
	readUntil := func(what string, rctx context.Context, ok func(ev map[string]any) bool) {
		t.Helper()
		for {
			_, b, err := c.Read(rctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", what, err)
			}
			var ev map[string]any
			_ = json.Unmarshal(b, &ev)
			seq := int64(ev["seq"].(float64))
			if ev["type"] != "snapshot" && seq <= lastSeq {
				t.Fatalf("seq %d after %d", seq, lastSeq)
			}
			lastSeq = seq
			if ok(ev) {
				return
			}
		}
	}
	var requestID string
	findPerm := func(it map[string]any) bool {
		if it["kind"] == "permission" && it["resolved"] == nil {
			requestID = it["requestId"].(string)
			return true
		}
		return false
	}
	readUntil("permission", ctx, func(ev map[string]any) bool {
		switch ev["type"] {
		case "item":
			return findPerm(ev["item"].(map[string]any))
		case "snapshot":
			for _, it := range ev["items"].([]any) {
				if findPerm(it.(map[string]any)) {
					return true
				}
			}
		}
		return false
	})
	select {
	case a := <-hostAlerts:
		if a.Kind != "approval" || a.Source != "fake" {
			t.Fatalf("alert: %+v", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no approval alert on the host")
	}
	if code, out := call("POST", hostAPI+"/sessions/"+sid+"/permission", map[string]string{"requestId": requestID, "optionId": "allow"}, gi.Token); code != 200 {
		t.Fatalf("answer: %d %v", code, out)
	}
	idle := func(ev map[string]any) bool {
		return ev["type"] == "summary" && ev["summary"].(map[string]any)["status"] == "idle"
	}
	readUntil("turn end", ctx, idle)

	// The stream outlives the agent server's 15 s read timeout (pings keep it alive).
	time.Sleep(16 * time.Second)
	if code, _ := call("POST", hostAPI+"/sessions/"+sid+"/prompt", map[string]string{"text": "plain"}, gi.Token); code != 200 {
		t.Fatal("second prompt")
	}
	readUntil("second turn", ctx, idle)

	// Revoking the phone ends its open stream within seconds and refuses new requests.
	if _, err := hs.DB.Exec("UPDATE peers SET status='revoked' WHERE id=?", phone.ID); err != nil {
		t.Fatal(err)
	}
	rctx, rcancel := context.WithTimeout(ctx, 6*time.Second)
	defer rcancel()
	for {
		if _, _, err := c.Read(rctx); err != nil {
			if rctx.Err() != nil {
				t.Fatal("stream survived revocation")
			}
			break
		}
	}
	if code, _ := call("GET", hostAPI+"/sessions", nil, gi.Token); code != 403 {
		t.Fatalf("revoked phone still reaches agents: %d", code)
	}
	// T3 paths are untouched by the agents prefix.
	if code, out := call("GET", "/d/local/", nil, gi.Token); code != 404 || out["code"] != "agents_unavailable" {
		t.Fatalf("local T3 route: %d %v", code, out)
	}
}
