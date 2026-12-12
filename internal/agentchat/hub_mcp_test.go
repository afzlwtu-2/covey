// Tests for the Agent Hub MCP registry API: seeding, masking for screens and paired devices, editing, apply.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHubMCPRegistryAPI(t *testing.T) {
	m, home := hubHome(t)
	c := &hubCall{t: t, h: m.Handler()}
	// Values under credential-like names stay only in the agent's own config.
	_ = os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"appwrite":{"command":"/home/x/.local/bin/mcp-appwrite","args":["--key","ARG-SECRET"],"env":{"APPWRITE_API_KEY":"ENV-SECRET","K":"plain"}},"docs":{"type":"http","url":"https://docs.example.com/mcp?key=URL-SECRET"}}}`), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"x\"\n[mcp_servers.appwrite]\ncommand = \"/usr/bin/mcp-appwrite\"\nargs = [\"ARG-SECRET\"]\n[mcp_servers.appwrite.env]\nAPPWRITE_API_KEY = \"ENV-SECRET\"\n"), 0o600)

	code, out := c.do("GET", "/hub/mcp", "", nil)
	if code != 200 {
		t.Fatalf("get: %d %v", code, out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "ENV-SECRET") {
		t.Fatal("an env value reached the screen")
	}
	servers := out["registry"].(map[string]any)["servers"].(map[string]any)
	app := servers["appwrite"].(map[string]any)
	if app["agents"].(map[string]any)["claude"] != true || app["agents"].(map[string]any)["codex"] != true {
		t.Fatalf("appwrite %v", app)
	}
	reg, _ := os.ReadFile(filepath.Join(home, ".afzl-covey", "mcp", "servers.json"))
	if strings.Contains(string(reg), "ENV-SECRET") {
		t.Fatal("the registry copied an env credential")
	}

	// A paired device without manage sees names and agents, never commands, args or URLs.
	c.hubLevel = "read"
	_, out = c.do("GET", "/hub/mcp", "peer1", nil)
	raw, _ = json.Marshal(out)
	for _, s := range []string{"ARG-SECRET", "URL-SECRET", "mcp-appwrite"} {
		if strings.Contains(string(raw), s) {
			t.Fatalf("peer saw %s: %s", s, raw)
		}
	}

	// Add a server for Claude with credentials from the store, then apply.
	c.hubLevel = ""
	if code, out := c.do("POST", "/hub/mcp/servers", "", map[string]any{"name": "bad name", "def": map[string]any{"command": "x"}}); code != 400 {
		t.Fatalf("bad name: %d %v", code, out)
	}
	code, out = c.do("POST", "/hub/mcp/servers", "", map[string]any{"name": "tool",
		"def": map[string]any{"command": "/usr/bin/tool", "secret_env": "tool/env"}, "agents": map[string]bool{"claude": true}})
	if code != 200 {
		t.Fatalf("add: %d %v", code, out)
	}
	changes := out["plan"].(map[string]any)["changes"].([]any)
	if len(changes) != 1 || changes[0].(map[string]any)["op"] != "add" {
		t.Fatalf("plan %v", changes)
	}
	code, out = c.do("POST", "/hub/mcp/apply", "", nil)
	if code != 200 || len(out["written"].([]any)) != 1 {
		t.Fatalf("apply: %d %v", code, out)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	if !strings.Contains(string(b), `"secret","env","tool/env","--","/usr/bin/tool"`) && !strings.Contains(string(b), `"tool/env"`) {
		t.Fatalf("claude config: %s", b)
	}
	if !strings.Contains(string(b), "ENV-SECRET") {
		t.Fatal("apply lost the agent's own credential")
	}
	// Turn it off for Claude: the next apply removes it.
	if code, _ := c.do("POST", "/hub/mcp/agent", "", map[string]any{"name": "tool", "target": "claude", "on": false}); code != 200 {
		t.Fatal(code)
	}
	c.do("POST", "/hub/mcp/apply", "", nil)
	b, _ = os.ReadFile(filepath.Join(home, ".claude.json"))
	if strings.Contains(string(b), "tool/env") {
		t.Fatalf("tool not removed: %s", b)
	}
	if code, _ := c.do("DELETE", "/hub/mcp/servers?name=nope", "", nil); code != 400 {
		t.Fatalf("delete unknown: %d", code)
	}
}
