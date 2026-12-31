// Tests Covey's MCP server for agents with a key: who may connect, sessions, calls and removed keys, and connecting and disconnecting the coding agents of a device.
package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"covey/internal/mcpgate"
	"covey/internal/mcpreg"
)

func addTestKey(t *testing.T, state, name string) string {
	t.Helper()
	key := "covey_test_" + name
	if err := editMCPKeys(state, func(k *mcpKeys) error {
		k.Keys = append(k.Keys, mcpKey{Name: name, Hash: keyHash(key)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAgentsConnectWithAKey(t *testing.T) {
	home, state := t.TempDir(), shortState(t)
	t.Setenv("HOME", home)
	key, other := addTestKey(t, state, "vscode"), addTestKey(t, state, "other")
	srv := &mcpKeyServer{ctx: context.Background(), state: state, sessions: map[string]*mcpKeySession{}}
	web := httptest.NewServer(srv)
	defer web.Close()
	defer srv.close()
	call := func(key, session, body string, headers ...string) (int, string, http.Header) {
		t.Helper()
		r, _ := http.NewRequest(http.MethodPost, web.URL+"/mcp", strings.NewReader(body))
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		if session != "" {
			r.Header.Set("Mcp-Session-Id", session)
		}
		for i := 0; i+1 < len(headers); i += 2 {
			if headers[i] == "Host" {
				r.Host = headers[i+1]
			} else {
				r.Header.Set(headers[i], headers[i+1])
			}
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Header
	}
	const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"vscode"}}}`
	for name, c := range map[string]struct {
		key     string
		headers []string
		want    int
	}{
		"no key":         {"", nil, http.StatusUnauthorized},
		"wrong key":      {"covey_x", nil, http.StatusUnauthorized},
		"a web page":     {key, []string{"Origin", "https://evil.example"}, http.StatusForbidden},
		"a rebound name": {key, []string{"Host", "evil.example"}, http.StatusForbidden},
	} {
		if code, _, _ := call(c.key, "", hello, c.headers...); code != c.want {
			t.Errorf("%s: %d", name, code)
		}
	}
	code, body, h := call(key, "", hello)
	session := h.Get("Mcp-Session-Id")
	if code != http.StatusOK || session == "" || !strings.Contains(body, `"name":"covey"`) || strings.Contains(body, `"listChanged":true`) {
		t.Fatalf("initialize: %d %s", code, body)
	}
	if code, _, _ := call(key, session, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != http.StatusAccepted {
		t.Fatalf("notification: %d", code)
	}
	if code, body, _ := call(key, session, `{"jsonrpc":"2.0","id":"two","method":"tools/list"}`); code != http.StatusOK || !strings.Contains(body, `"run_command"`) || !strings.Contains(body, `"id":"two"`) {
		t.Fatalf("tools: %d %.300s", code, body)
	}
	if code, body, _ := call(key, session, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mcp","arguments":{"action":"list"}}}`); code != http.StatusOK || !strings.Contains(body, "port_expose") {
		t.Fatalf("call: %d %s", code, body)
	}
	// The owner's commands stay the owner's.
	if _, body, _ := call(key, session, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"covey_cli","arguments":{"args":["mcp","key","add","more"]}}}`); !strings.Contains(body, `"isError":true`) {
		t.Fatalf("an agent made itself a key: %s", body)
	}
	if code, _, _ := call(other, session, `{"jsonrpc":"2.0","id":5,"method":"ping"}`); code != http.StatusNotFound {
		t.Fatalf("another key used the session: %d", code)
	}
	if k, _ := readMCPKeys(state); k.Keys[0].Used == 0 || k.Keys[1].Used != 0 {
		t.Fatalf("last use %+v", k.Keys)
	}
	if b, _ := os.ReadFile(mcpKeysFile(state)); strings.Contains(string(b), key) {
		t.Fatal("the key itself is kept")
	}
	// A removed key ends at once, also in an open session.
	if err := mcpKeyCommand(state, []string{"remove", "vscode"}); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := call(key, session, `{"jsonrpc":"2.0","id":6,"method":"ping"}`); code != http.StatusUnauthorized {
		t.Fatalf("a removed key works: %d", code)
	}
	for _, bad := range [][]string{{"add", "other"}, {"add", "a/b"}, {"add", ""}, {"remove", "none"}, {"x"}} {
		if err := mcpKeyCommand(state, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestConnectAndDisconnectAgents(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, ".claude.json")
	_ = os.WriteFile(file, []byte(`{"mcpServers":{"tool":{"command":"/bin/tool"}}}`), 0o600)
	servers := func() map[string]any {
		t.Helper()
		b, _ := os.ReadFile(file)
		var c struct{ MCPServers map[string]any }
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		return c.MCPServers
	}
	covey := mcpreg.Def{Command: "/usr/bin/covey", Args: []string{"mcp"}}
	for range 2 { // again after a disconnect
		if names, err := mcpgate.Connect(home, covey); err != nil || len(names) != 1 {
			t.Fatalf("%v %v", names, err)
		}
		if moved, _, err := mcpgate.OnDemand(context.Background(), home, false); err != nil || len(moved) != 1 {
			t.Fatalf("moved %v %v", moved, err)
		}
		if s := servers(); len(s) != 1 || s["covey"] == nil {
			t.Fatalf("connected: %v", s)
		}
		if _, err := mcpgate.Disconnect(home); err != nil {
			t.Fatal(err)
		}
		if s := servers(); len(s) != 1 || s["tool"] == nil {
			t.Fatalf("disconnected: %v", s)
		}
	}
}

func TestAgentsProgramBringsTheCoveyMCP(t *testing.T) {
	has := func(ids ...string) bool {
		return slices.ContainsFunc(neededPackagesOn("linux-aarch64", ids, nil), func(p neededPackage) bool { return p.id == "linux-aarch64-mcp" })
	}
	if !has("mcp") || !has("mcp", "files") || has("mcp", "agents") || has("claude", "mcp") {
		t.Fatal("the Covey MCP's own program is needed exactly when Agents is not there")
	}
}
