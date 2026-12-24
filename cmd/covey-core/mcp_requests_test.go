// Tests the requests tool against a real chat API: adding, changing and listing a project's requests, and what session_start reports of them.
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/agentchat"
)

func TestRequestsTool(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(home, "app")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	state := shortState(t)
	m := agentchat.NewManager(state, &agentchat.Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/nonexistent"} }})
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: m.Handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	e, ctx := &mcpEnv{state: state}, context.Background()
	call := func(args string) (string, error) {
		var a map[string]any
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			t.Fatal(err)
		}
		a["folder"] = proj
		res, err := toolRequests(ctx, e, a)
		b, _ := json.Marshal(res)
		return string(b), err
	}
	if out, err := call(`{"action":"list"}`); err != nil || out != `{"finished":0,"items":[]}` {
		t.Fatalf("empty: %s %v", out, err)
	}
	out, err := call(`{"action":"save","items":[{"title":"Show the timer","detail":"attended only"},{"title":"Fix updates","status":"in_progress"}]}`)
	if err != nil || !strings.Contains(out, `"title":"Show the timer"`) || !strings.Contains(out, `"status":"in_progress"`) {
		t.Fatalf("add: %s %v", out, err)
	}
	if out, err = call(`{"action":"save","items":[{"id":1,"status":"done","note":"checked on a phone"}]}`); err != nil || strings.Contains(out, "timer") || !strings.Contains(out, `"finished":1`) {
		t.Fatalf("done: %s %v", out, err)
	}
	if out, err = call(`{"action":"list","all":true}`); err != nil || !strings.Contains(out, "checked on a phone") || !strings.Contains(out, "attended only") {
		t.Fatalf("all: %s %v", out, err)
	}
	if out, err = call(`{"action":"save","items":[{"id":2,"status":"blocked","note":"May I publish it?","options":["Yes","Not now"]}]}`); err != nil || !strings.Contains(out, `"options":["Yes","Not now"]`) {
		t.Fatalf("options: %s %v", out, err)
	}
	for _, bad := range []string{`{"action":"save"}`, `{"action":"save","items":["x"]}`, `{"action":"save","items":[{"id":1,"status":"maybe"}]}`, `{"action":"burn"}`} {
		if out, err := call(bad); err == nil {
			t.Errorf("%s accepted: %s", bad, out)
		}
	}
	res, err := toolSessionStart(ctx, e, map[string]any{"folder": proj, "task": "go on"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.(map[string]any)["open_requests"])
	if !strings.Contains(string(b), "Fix updates") || strings.Contains(string(b), "Show the timer") {
		t.Fatalf("session_start: %s", b)
	}
}
