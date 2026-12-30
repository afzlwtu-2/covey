// Tests the background_chat tool: each action's call to the chat API, what it returns, and what it refuses.
package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/agentchat"
)

func TestBackgroundChatTool(t *testing.T) {
	state := shortState(t)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), agentchat.Prefix)+" "+string(b))
		switch {
		case strings.HasSuffix(r.URL.Path, "/child-options"):
			_, _ = io.WriteString(w, `[{"provider":"codex","name":"Codex","models":[{"id":"m1","name":"M 1"}],"accounts":[{"account":"default","used_percent":12}]}]`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/children"):
			_, _ = io.WriteString(w, `[{"id":"c1","title":"Review","provider_name":"Codex","status":"working","cwd":"/tmp/x"}]`)
		case r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"chat":"c1","state":"done","reply":"All good"}`)
		default:
			_, _ = io.WriteString(w, `{"chat":"c1","state":"working"}`)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	e := &mcpEnv{state: state, chat: "p1"}
	for _, c := range []struct{ args, call, want string }{
		{`{"action":"options"}`, `GET /child-options `, `"models":["m1"]`},
		{`{"action":"start","agent":"codex","message":"Review it","files":["a.md"]}`, `POST /sessions/p1/children {"provider":"codex","prompt":"Review it","files":["a.md"]}`, `sends this chat a message`},
		{`{"action":"send","chat":"c1","message":"And b.md?"}`, `POST /sessions/p1/children/c1/prompt {"text":"And b.md?"}`, `"working"`},
		{`{"action":"send","chat":"c1","message":"More","wait":90}`, `GET /sessions/p1/children/c1?wait=55 `, `All good`},
		{`{"action":"read","chat":"c1"}`, `GET /sessions/p1/children/c1?wait=0 `, `All good`},
		{`{"action":"list"}`, `GET /sessions/p1/children `, `"state":"working"`},
		{`{"action":"stop","chat":"c1"}`, `POST /sessions/p1/children/c1/stop `, `"chat":"c1"`},
		{`{"action":"delete","chat":"c1"}`, `DELETE /sessions/p1/children/c1 `, `"deleted":"c1"`},
	} {
		var a map[string]any
		if err := json.Unmarshal([]byte(c.args), &a); err != nil {
			t.Fatal(err)
		}
		res, err := toolBackgroundChat(context.Background(), e, a)
		b, _ := json.Marshal(res)
		if err != nil || len(calls) == 0 || calls[len(calls)-1] != c.call || !strings.Contains(string(b), c.want) {
			t.Errorf("%s: %s %v\ncalls %q", c.args, b, err, calls)
		}
	}
	n := len(calls)
	for _, a := range []map[string]any{{"action": "start", "agent": "codex"}, {"action": "read"}, {"action": "send", "chat": "c1"}, {"action": "burn"}} {
		if res, err := toolBackgroundChat(context.Background(), e, a); err == nil {
			t.Errorf("%v accepted: %v", a, res)
		}
	}
	if _, err := toolBackgroundChat(context.Background(), &mcpEnv{state: state}, map[string]any{"action": "list"}); err == nil || len(calls) != n {
		t.Errorf("a terminal agent has no chat to start one from: %v", err)
	}
}

// A background chat finds itself although the owner's list leaves it out, and leaves the
// project lock to the chat that started it.
func TestSessionStartInABackgroundChat(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(home, "app")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	state := shortState(t)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != agentchat.Prefix {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		list := []agentchat.Info{{ID: "p1", Cwd: proj, Status: agentchat.StatusWorking, Live: true}}
		if r.URL.Query().Get("background") == "1" {
			list = append(list, agentchat.Info{ID: "c1", Parent: "p1", Cwd: proj, Status: agentchat.StatusWorking, Live: true})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"sessions": list})
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	start := func(chat string) map[string]any {
		res, err := toolSessionStart(context.Background(), &mcpEnv{state: state, chat: chat}, map[string]any{"folder": proj, "task": "work"})
		if err != nil {
			t.Fatal(err)
		}
		return res.(map[string]any)["lock"].(map[string]any)
	}
	if l := start("c1"); l["state"] != "parent" || l["locked"] == true {
		t.Fatalf("a background chat must not claim a free lock: %+v", l)
	}
	if l := start("p1"); l["state"] != "claimed" {
		t.Fatalf("the parent claims it: %+v", l)
	}
	if l := start("c1"); l["state"] != "parent" {
		t.Fatalf("the parent's lock is not another session's: %+v", l)
	}
}
