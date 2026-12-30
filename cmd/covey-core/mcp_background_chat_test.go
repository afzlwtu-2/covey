// Tests the background_chat tool: each action's call to the chat API, what it returns, and what it refuses.
package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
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
