// Tests the Covey MCP server's protocol (initialize, tools/list, tools/call, errors), its argument helpers and which chat requests carry an operator grant.
package main

import (
	"bufio"
	"covey/internal/mcpgate"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/agentchat"
	"covey/internal/opgrant"
)

func TestMCPProtocol(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, ".afzl-covey")
	if err := os.MkdirAll(filepath.Join(hub, "memories"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte("# Shared\nAlways print date -u.\n"), 0o600)
	_ = os.WriteFile(filepath.Join(hub, "memories", "MEMORIES.md"), []byte("- 2026-12-13: likes tea\n"), 0o600)
	proj := filepath.Join(home, "proj", "app")
	_ = os.MkdirAll(proj, 0o700)
	_ = os.WriteFile(filepath.Join(home, "proj", "AGENTS.md"), []byte("Project rule: run check.sh"), 0o600)
	e := &mcpEnv{state: t.TempDir(), browsers: &mcpBrowsers{open: map[string]*mcpBrowser{}}, ports: &mcpPorts{}, route: func() (string, string) { return "", "" }}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- mcpCommand(e, inR, outW); _ = outW.Close() }()
	rd := bufio.NewReader(outR)
	send := func(v string) {
		if _, err := io.WriteString(inW, v+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() map[string]any {
		t.Helper()
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		return m
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"brand-new-agent","version":"1"}}}`)
	r := recv()["result"].(map[string]any)
	if r["protocolVersion"] != "2025-03-26" || r["serverInfo"].(map[string]any)["name"] != "covey" {
		t.Fatalf("initialize: %v", r)
	}
	// An agent that knows nothing about Covey is sent to the shared rules: here they would be cut.
	if ins := r["instructions"].(string); !strings.Contains(ins, "Call agent_rules") || len(ins) > mcpTextMax {
		t.Fatalf("instructions (%d bytes): %s", len(ins), ins)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tools := recv()["result"].(map[string]any)["tools"].([]any)
	seen := map[string]bool{}
	for _, x := range tools {
		tl := x.(map[string]any)
		name := tl["name"].(string)
		if seen[name] || tl["description"] == "" || tl["inputSchema"].(map[string]any)["type"] != "object" {
			t.Fatalf("bad tool %v", tl)
		}
		seen[name] = true
	}
	for _, want := range []string{"session_start", "agent_rules", "mcp", "ask_user", "notify_user", "browser", "hub_write", "memory_add", "chat_summary", "requests", "background_chat"} {
		if !seen[want] {
			t.Fatalf("missing tool %s", want)
		}
	}
	if seen["port_expose"] || seen["session_status"] {
		t.Fatal("a less used tool is listed for every agent")
	}
	call := func(args string) string {
		t.Helper()
		send(`{"jsonrpc":"2.0","id":30,"method":"tools/call","params":{"name":"mcp","arguments":` + args + `}}`)
		c := recv()["result"].(map[string]any)["content"].([]any)[0].(map[string]any)
		return c["text"].(string)
	}
	if out := call(`{"action":"list"}`); !strings.Contains(out, "covey: ") || !strings.Contains(out, "port_expose") {
		t.Fatalf("list: %s", out)
	}
	if out := call(`{"action":"tools","server":"covey","query":"localhost port"}`); !strings.Contains(out, "port_expose(port, device?") || strings.Contains(out, "cli_tools") {
		t.Fatalf("tools: %s", out)
	}
	if out := call(`{"action":"tools","server":"covey","tool":"browser"}`); !strings.Contains(out, "ratio") {
		t.Fatalf("full schema: %s", out)
	}
	if out := call(`{"action":"call","server":"covey","tool":"agent_rules","arguments":{"folder":"` + proj + `"}}`); !strings.Contains(out, "Always print date -u.") {
		t.Fatalf("call: %s", out)
	}
	for _, bad := range []string{`{"action":"call","server":"none","tool":"x"}`, `{"action":"tools"}`, `{"action":"call","server":"covey","tool":"none"}`} {
		if out := call(bad); !strings.Contains(out, "no ") && !strings.Contains(out, "required") {
			t.Errorf("%s: %s", bad, out)
		}
	}
	// The browser_* tools are merged into browser; their names stay callable but unlisted.
	for name := range seen {
		if strings.HasPrefix(name, "browser_") {
			t.Fatalf("legacy tool %s is listed", name)
		}
	}
	// (profiles reads this device's browser profiles without starting a browser.)
	send(`{"jsonrpc":"2.0","id":24,"method":"tools/call","params":{"name":"browser_profiles","arguments":{"device":"this"}}}`)
	if r := recv()["result"].(map[string]any); r["isError"] == true {
		t.Fatalf("legacy alias call: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":25,"method":"tools/call","params":{"name":"browser","arguments":{"action":"profiles","device":"this"}}}`)
	if r := recv()["result"].(map[string]any); r["isError"] == true {
		t.Fatalf("browser action call: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":26,"method":"tools/call","params":{"name":"browser","arguments":{"action":"fly"}}}`)
	if r := recv()["result"].(map[string]any); r["isError"] != true {
		t.Fatalf("unknown action accepted: %v", r)
	}
	send(`{"jsonrpc":"2.0","id":20,"method":"resources/list"}`)
	res := recv()["result"].(map[string]any)["resources"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["name"] != "AGENTS.md" {
		t.Fatalf("resources: %v", res)
	}
	uri := res[1].(map[string]any)["uri"].(string)
	send(`{"jsonrpc":"2.0","id":21,"method":"resources/read","params":{"uri":"` + uri + `"}}`)
	if c := recv()["result"].(map[string]any)["contents"].([]any); !strings.Contains(c[0].(map[string]any)["text"].(string), "likes tea") {
		t.Fatalf("read: %v", c)
	}
	send(`{"jsonrpc":"2.0","id":22,"method":"resources/read","params":{"uri":"file:///etc/passwd"}}`)
	if m := recv(); m["error"] == nil {
		t.Fatalf("read outside the hub: %v", m)
	}
	send(`{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"agent_rules","arguments":{"folder":"` + proj + `"}}}`)
	text := recv()["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "Always print date -u.") || !strings.Contains(text, "Project rule: run check.sh") {
		t.Fatalf("agent_rules: %s", text)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if m := recv(); m["error"] == nil {
		t.Fatalf("unknown tool: %v", m)
	}
	send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"covey_cli","arguments":{"args":["revoke","x"]}}}`)
	if res := recv()["result"].(map[string]any); res["isError"] != true {
		t.Fatalf("a denied command ran: %v", res)
	}
	send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ask_user","arguments":{"question":"x"}}}`)
	if res := recv()["result"].(map[string]any); res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "Covey chat") {
		t.Fatalf("ask outside a chat: %v", res)
	}
	send(`{"jsonrpc":"2.0","id":6,"method":"ping"}`)
	if m := recv(); m["id"] != float64(6) || m["result"] == nil {
		t.Fatalf("ping: %v", m)
	}
	send(`{"jsonrpc":"2.0","id":7,"method":"prompts/get"}`)
	if m := recv(); m["error"].(map[string]any)["code"] != float64(-32601) {
		t.Fatalf("unknown method: %v", m)
	}
	send(`not json`)
	if m := recv(); m["error"].(map[string]any)["code"] != float64(-32700) {
		t.Fatalf("parse error: %v", m)
	}
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not end with its input")
	}
}

func TestToolResultImage(t *testing.T) {
	r := toolResult(mcpImage{PNG: []byte{1, 2}, Note: "n"}, nil)
	c := r.(map[string]any)["content"].([]any)
	if c[0].(map[string]any)["type"] != "image" || c[1].(map[string]any)["text"] != "n" {
		t.Fatalf("%v", r)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"data":"AQI="`) {
		t.Fatalf("image data not base64: %s", b)
	}
}

func TestLocalhostPort(t *testing.T) {
	for raw, want := range map[string]int{"http://localhost:5173/x": 5173, "http://127.0.0.1/": 80, "https://[::1]/": 443, "https://example.com:8080/": 0, "file:///tmp/x": 0} {
		if got, _ := localhostPort(raw); got != want {
			t.Fatalf("%s: %d want %d", raw, got, want)
		}
	}
}

func TestGrantedPath(t *testing.T) {
	p := agentchat.Prefix
	for path, want := range map[string]bool{p + "/sessions": true, p + "/sessions/abc/prompt": true, p + "/sessions/abc/answer": false, p + "/sessions/abc/x/prompt": false, p + "/hub": false} {
		if grantedPath("POST", path) != want {
			t.Fatalf("%s: want %v", path, want)
		}
	}
	if grantedPath("GET", p+"/sessions") {
		t.Fatal("GET carries no grant")
	}
	grants := opgrant.Open(t.TempDir())
	if tok := operatorGrantFor(grants, nil)("peer", p+"/sessions/abc/prompt"); tok != "" {
		t.Fatal("no manager, no grant")
	}
}

func TestChatOfProcessFromAncestor(t *testing.T) {
	t.Setenv("COVEY_CHAT_ID", "")
	if parentPID(os.Getpid()) != os.Getppid() {
		t.Fatalf("parent pid %d want %d", parentPID(os.Getpid()), os.Getppid())
	}
	t.Setenv("COVEY_CHAT_ID", "c-123")
	if chatOfProcess(os.Getpid()) != "c-123" {
		t.Fatal("env not used")
	}
}

func TestClientAgentAndLinks(t *testing.T) {
	for name, want := range map[string]string{"claude-code": "claude", "codex-mcp-client": "codex", "qwen-code": "qwen", "gemini-cli-mcp-client": "gemini", "brand-new": ""} {
		if got := clientAgent(name); got != want {
			t.Fatalf("%s: %q", name, got)
		}
	}
}

// Every session of every agent pays for these texts, and clients cut long ones.
func TestMCPTextsStayShort(t *testing.T) {
	if len(mcpInstructions) > 1200 {
		t.Errorf("the instructions have %d bytes", len(mcpInstructions))
	}
	total := 0
	for _, tool := range mcpTools() {
		if len(tool.Description) > mcpTextMax {
			t.Errorf("%s: description of %d bytes", tool.Name, len(tool.Description))
		}
		if coreTools[tool.Name] {
			b, _ := json.Marshal(tool)
			total += len(b)
			if len(tool.Description) > 1000 {
				t.Errorf("%s is listed for every agent and has %d bytes of description", tool.Name, len(tool.Description))
			}
		}
	}
	if total > 17<<10 {
		t.Errorf("the listed tools take %d bytes", total)
	}
}

func TestLongToolListsShowNames(t *testing.T) {
	var tools []mcpgate.Tool
	for i := range 300 {
		tools = append(tools, mcpgate.Tool{Name: fmt.Sprintf("tool_%d", i), Description: "Does something useful with item " + fmt.Sprint(i)})
	}
	if out := gateLines(tools, ""); len(out) > toolLinesMax || !strings.HasPrefix(out, "300 tools;") || !strings.Contains(out, "tool_299") {
		t.Fatalf("%d bytes: %.200s", len(out), out)
	}
	if out := gateLines(tools, "item 299"); out != "tool_299(): Does something useful with item 299\n" {
		t.Fatalf("query: %q", out)
	}
}
