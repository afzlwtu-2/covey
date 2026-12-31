// Tests servers on demand with a real small MCP server (this test binary): nothing starts before a call, remembered tools, project choices, a changed definition, addresses, and the one-time change of the agents' configs.
package mcpgate

import (
	"bufio"
	"context"
	"covey/internal/mcpreg"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if log := os.Getenv("FAKE_MCP_LOG"); log != "" {
		fakeServer(log)
		return
	}
	os.Exit(m.Run())
}

// fakeServer asks for its client's roots during a call and answers with them.
func fakeServer(log string) {
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	fmt.Fprintln(f, "start")
	defer fmt.Fprintln(f, "end")
	fmt.Println("a line of logging on standard output")
	in := bufio.NewScanner(os.Stdin)
	var call json.RawMessage
	for in.Scan() {
		var m struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
			Result struct{ Roots []struct{ URI string } }
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		say := func(id json.RawMessage, result string) {
			fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", id, result)
		}
		switch {
		case m.Method == "initialize":
			say(m.ID, `{"protocolVersion":"2025-06-18","instructions":"# Greets people. Then more.","serverInfo":{"name":"fake"},"capabilities":{}}`)
		case m.Method == "tools/list":
			say(m.ID, `{"tools":[{"name":"greet","description":"Say hello. In detail.","inputSchema":{"type":"object","required":["who"],"properties":{"who":{},"loud":{}}}},{"name":"die"}]}`)
		case m.Method == "tools/call" && m.Params.Name == "die":
			fmt.Fprintln(os.Stderr, "out of luck")
			os.Exit(3)
		case m.Method == "tools/call":
			call = m.ID
			fmt.Println(`{"jsonrpc":"2.0","id":"r1","method":"roots/list"}`)
		case string(m.ID) == `"r1"`:
			say(call, fmt.Sprintf(`{"content":[{"type":"text","text":%q}]}`, m.Result.Roots[0].URI))
		}
	}
}

func setup(t *testing.T, servers map[string]mcpreg.Server) (*Gate, string) {
	t.Helper()
	home := t.TempDir()
	log := filepath.Join(home, "log")
	if servers == nil {
		servers = map[string]mcpreg.Server{}
	}
	servers["fake"] = mcpreg.Server{Def: mcpreg.Def{Command: os.Args[0], Env: map[string]string{"FAKE_MCP_LOG": log}}, Agents: map[string]bool{}}
	servers["covey"] = mcpreg.Server{Def: mcpreg.Def{Command: "/usr/bin/covey", Args: []string{"mcp"}}, Agents: map[string]bool{"claude": true}}
	if err := mcpreg.Save(Hub(home), mcpreg.Registry{Servers: servers}); err != nil {
		t.Fatal(err)
	}
	g := &Gate{Home: home, State: filepath.Join(home, "state"), Agent: "claude", Dir: home, Project: filepath.Join(home, "proj")}
	t.Cleanup(g.Close)
	return g, log
}

func starts(log string) int {
	b, _ := os.ReadFile(log)
	return strings.Count(string(b), "start")
}

func TestServersStartOnlyWhenUsed(t *testing.T) {
	g, log := setup(t, nil)
	ctx := context.Background()
	list, err := g.Servers()
	if err != nil || len(list) != 1 || list[0].Name != "fake" || list[0].Tools != 0 || starts(log) != 0 {
		t.Fatalf("list %+v %v, %d starts", list, err, starts(log))
	}
	l, err := g.Tools(ctx, "fake")
	if err != nil || len(l.Tools) != 2 || starts(log) != 1 {
		t.Fatalf("tools %+v %v", l, err)
	}
	if s := l.Tools[0].Signature(); s != "greet(who, loud?): Say hello" {
		t.Fatalf("signature %q", s)
	}
	raw, err := g.Call(ctx, "fake", "greet", map[string]any{"who": "you"})
	if err != nil || !strings.Contains(string(raw), "file://"+g.Dir) || starts(log) != 1 {
		t.Fatalf("call %s %v, %d starts", raw, err, starts(log))
	}
	// Another session knows the tools without starting anything.
	again := &Gate{Home: g.Home, State: g.State, Agent: "codex"}
	if l, ok := again.Known("fake"); !ok || len(l.Tools) != 2 {
		t.Fatalf("not remembered: %+v", l)
	}
	if list, _ := again.Servers(); list[0].About != "Greets people" || list[0].Tools != 2 || starts(log) != 1 {
		t.Fatalf("remembered list %+v", list)
	}
	// A server that dies says why, and the next call starts it again.
	if _, err = g.Call(ctx, "fake", "die", nil); err == nil || !strings.Contains(err.Error(), "out of luck") {
		t.Fatalf("death: %v", err)
	}
	if _, err = g.Call(ctx, "fake", "greet", nil); err != nil || starts(log) != 2 {
		t.Fatalf("after its death: %v, %d starts", err, starts(log))
	}
	// A cancelled call returns at once and leaves the server usable.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = g.Call(gone, "fake", "greet", nil); err == nil {
		t.Fatal("a cancelled call went on")
	}
	g.Close()
	if b, _ := os.ReadFile(log); strings.Count(string(b), "end") != 1 {
		t.Fatalf("it did not end with the session: %s", b)
	}
	if _, err = g.Call(ctx, "covey", "x", nil); err == nil {
		t.Fatal("Covey offers itself")
	}
	// Agents that start it differently each keep their list.
	other := &Gate{Home: g.Home, State: g.State, Agent: "qwen"}
	r0, _, _ := mcpreg.Load(Hub(g.Home))
	own := r0.Servers["fake"]
	own.Override = map[string]mcpreg.Def{"qwen": {Command: own.Command, Args: []string{"-qwen"}, Env: own.Env}}
	r0.Servers["fake"] = own
	_ = mcpreg.Save(Hub(g.Home), r0)
	if _, err := other.Tools(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	other.Close()
	if _, ok := g.Known("fake"); !ok {
		t.Fatal("another agent's start replaced this one's list")
	}
	// A changed definition is asked again.
	r, _, _ := mcpreg.Load(Hub(g.Home))
	s := r.Servers["fake"]
	s.Args = []string{"-x"}
	r.Servers["fake"] = s
	_ = mcpreg.Save(Hub(g.Home), r)
	if _, ok := g.Known("fake"); ok {
		t.Fatal("the tools of an older definition count")
	}
}

func TestServerAtAnAddress(t *testing.T) {
	signIn := false
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if signIn {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var m struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != "s1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Mcp-Session-Id", "s1")
		switch m.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"serverInfo":{"name":"web","title":"Docs"}}}`, m.ID)
		case "tools/list": // the answer comes after another event, over two data lines
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\ndata: {\"jsonrpc\":\"2.0\",\ndata: \"id\":%s,\"result\":{\"tools\":[{\"name\":\"find\"}]}}\n\n", m.ID)
		case "tools/call":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":1,"message":"no such page"}}`, m.ID)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer web.Close()
	g, _ := setup(t, map[string]mcpreg.Server{"docs": {Def: mcpreg.Def{Type: "http", URL: web.URL}}})
	l, err := g.Tools(context.Background(), "docs")
	if err != nil || len(l.Tools) != 1 || l.Tools[0].Name != "find" || l.Title != "Docs" {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err = g.Call(context.Background(), "docs", "find", nil); err == nil || err.Error() != "no such page" {
		t.Fatalf("call: %v", err)
	}
	signIn = true
	g.Stop("docs")
	if _, err = g.Call(context.Background(), "docs", "find", nil); err == nil || !strings.Contains(err.Error(), "sign-in") {
		t.Fatalf("sign-in: %v", err)
	}
}

func TestProjectChoices(t *testing.T) {
	g, _ := setup(t, nil)
	hub, proj := Hub(g.Home), g.Project
	set := func(dir, name string, on bool) {
		t.Helper()
		if err := SetProject(hub, dir, name, on); err != nil {
			t.Fatal(err)
		}
	}
	set(proj, "fake", true)
	set(proj, "b", true)
	if list, _ := g.Servers(); !list[0].On {
		t.Fatalf("%+v", list)
	}
	sub := filepath.Join(proj, "sub")
	if got := ProjectServers(hub, sub); !slices.Equal(got, []string{"b", "fake"}) {
		t.Fatalf("subfolder %v", got)
	}
	if got := ProjectServers(hub, filepath.Dir(proj)); got != nil {
		t.Fatalf("the parent has them too: %v", got)
	}
	set(sub, "b", false)
	if got := ProjectServers(hub, sub); !slices.Equal(got, []string{"fake"}) || len(ProjectServers(hub, proj)) != 2 {
		t.Fatalf("own choice %v", got)
	}
	set(sub, "fake", false) // none here, although the project has some
	if got := ProjectServers(hub, sub); got == nil || len(got) != 0 {
		t.Fatalf("none %v", got)
	}
	for _, bad := range [][2]string{{"rel", "fake"}, {proj, "a b"}, {proj, ""}} {
		if SetProject(hub, bad[0], bad[1], true) == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	// Many chats at once lose nothing.
	done := make(chan error)
	for i := range 20 {
		go func() { done <- SetProject(hub, proj, fmt.Sprintf("s%d", i), true) }()
	}
	for range 20 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := len(ProjectServers(hub, proj)); n != 22 {
		t.Fatalf("%d servers after 20 at once", n)
	}
}

func TestOnDemandChangesAgentsOnce(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, ".claude.json")
	write := func(text string) {
		if err := os.WriteFile(claude, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const others = `"tool":{"command":"/bin/tool","args":["x"]},"keyed":{"command":"/bin/k","env":{"API_KEY":"SECRET"}},"away":{"type":"http","url":"http://127.0.0.1:1/mcp"}`
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Without Covey's own server nothing is taken away.
	write(`{"theme":"dark","mcpServers":{` + others + `}}`)
	if moved, _, err := OnDemand(ctx, home, false); err != nil || moved != nil {
		t.Fatalf("without covey: %v %v", moved, err)
	}
	if _, done, _ := loadProjects(Hub(home)); done {
		t.Fatal("marked as done")
	}
	_ = os.RemoveAll(Hub(home))
	write(`{"theme":"dark","mcpServers":{"covey":{"command":"/usr/bin/covey","args":["mcp"]},` + others + `}}`)
	moved, kept, err := OnDemand(ctx, home, false)
	if err != nil || !slices.Equal(moved, []string{"tool"}) || len(kept) != 2 {
		t.Fatalf("moved %v kept %v %v", moved, kept, err)
	}
	b, _ := os.ReadFile(claude)
	text := string(b)
	for _, want := range []string{`"covey"`, `"keyed"`, "SECRET", `"away"`, `"theme"`} {
		if !strings.Contains(text, want) {
			t.Errorf("%s is gone: %s", want, text)
		}
	}
	if strings.Contains(text, "/bin/tool") {
		t.Fatalf("still loaded: %s", text)
	}
	g := &Gate{Home: home, State: home, Agent: "claude"}
	list, _ := g.Servers()
	if len(list) != 3 || list[2].Name != "tool" || list[2].Loaded || !list[1].Loaded {
		t.Fatalf("offered %+v", list)
	}
	// What the owner loads again afterwards stays.
	write(strings.Replace(text, `"covey"`, `"later":{"command":"/bin/later"},"covey"`, 1))
	if moved, _, err = OnDemand(ctx, home, false); err != nil || moved != nil {
		t.Fatalf("ran again: %v %v", moved, err)
	}
	if b, _ := os.ReadFile(claude); !strings.Contains(string(b), "/bin/later") {
		t.Fatal("a server the owner added was taken away")
	}
}
