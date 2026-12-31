// Exercises the feedback tool through the chat API from a project other than Covey.
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/agentchat"
	"covey/internal/devmode"
)

func TestFeedbackTool(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "sample-project")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	state := shortState(t)
	manager := agentchat.NewManager(state, nil)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: manager.Handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	// No agent CLI around the test: run from an agent's terminal, the report would name its project.
	ctx, env := context.Background(), &mcpEnv{state: state, cliProc: &cliProc{}}
	report := map[string]any{
		"action": "report", "kind": "workflow", "title": "Lost selected device",
		"detail": "Open Projects, pick another device, and reopen the app.",
	}
	if _, err := toolFeedback(ctx, env, report); err == nil {
		t.Fatal("report accepted with Developer Mode off")
	}
	if _, err := devmode.Set(state, true); err != nil {
		t.Fatal(err)
	}
	start, err := toolSessionStart(ctx, env, map[string]any{"claim": false})
	if err != nil {
		t.Fatal(err)
	}
	if start.(map[string]any)["covey_feedback"] == nil {
		t.Fatal("session_start did not tell the other project how to report feedback")
	}
	for range 2 {
		if _, err := toolFeedback(ctx, env, report); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := devmode.Set(state, false); err != nil {
		t.Fatal(err)
	}
	got, err := toolFeedback(ctx, env, map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	list := got.(agentchat.FeedbackList)
	if list.ReportingEnabled || len(list.Reports) != 1 || list.Reports[0].Project != "sample-project" {
		t.Fatalf("feedback after Developer Mode was turned off: %+v", list)
	}
	reopened := agentchat.NewManager(state, nil).Handler()
	path := agentchat.Prefix + "/feedback"
	w := httptest.NewRecorder()
	reopened.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Reports) != 1 || list.Reports[0].Title != report["title"] {
		t.Fatalf("reopened: %d %s (%v)", w.Code, w.Body, err)
	}
	if _, err := devmode.Set(state, true); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"kind":"bug","title":"remote","detail":"report"}`))
	r.Header.Set(agentchat.PeerHeader, "other-device")
	w = httptest.NewRecorder()
	reopened.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("peer writing local feedback: %d %s", w.Code, w.Body)
	}

	// Mark done with resolution, reopen, then delete through MCP.
	id := list.Reports[0].ID
	if id <= 0 {
		t.Fatalf("expected assigned feedback id, got %+v", list.Reports[0])
	}
	got, err = toolFeedback(ctx, env, map[string]any{"action": "done", "id": id, "resolution": "Fixed in 0.3.23"})
	if err != nil {
		t.Fatalf("mark done: %v", err)
	}
	list = got.(agentchat.FeedbackList)
	if len(list.Reports) != 1 || !list.Reports[0].Done || list.Reports[0].Resolution != "Fixed in 0.3.23" {
		t.Fatalf("after mark done: %+v", list.Reports)
	}
	got, err = toolFeedback(ctx, env, map[string]any{"action": "reopen", "id": id})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	list = got.(agentchat.FeedbackList)
	if len(list.Reports) != 1 || list.Reports[0].Done || list.Reports[0].Resolution != "" {
		t.Fatalf("after reopen: %+v", list.Reports)
	}
	got, err = toolFeedback(ctx, env, map[string]any{"action": "delete", "id": id})
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	list = got.(agentchat.FeedbackList)
	if len(list.Reports) != 0 {
		t.Fatalf("after delete: %+v", list.Reports)
	}
}
