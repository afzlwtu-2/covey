// Tests `covey stuck`: the Claude Code hook installer keeps the owner's own hooks and installs once, and the hook passes Covey's note back to Claude only when the agent says the session repeats a failure.
package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/agentchat"
)

func TestStuckHookInstallKeepsOtherHooks(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(t.TempDir(), ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "settings.json")
	own := `{"model":"opus","hooks":{"PostToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"my-fmt"}]}],"Stop":[{"hooks":[{"type":"command","command":"ding"}]}]}}`
	if err := os.WriteFile(file, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	if msg, err := installStuckHook(state, file); err != nil || msg != "installed" {
		t.Fatalf("install: %q %v", msg, err)
	}
	if msg, _ := installStuckHook(state, file); msg != "already covey" {
		t.Fatalf("second install: %q", msg)
	}
	var got struct {
		Model string
		Hooks map[string][]map[string]any
	}
	b, _ := os.ReadFile(file)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "opus" || len(got.Hooks["Stop"]) != 1 || len(got.Hooks["PostToolUse"]) != 2 || len(got.Hooks["PostToolUseFailure"]) != 1 {
		t.Fatalf("settings after install: %s", b)
	}
	if !strings.Contains(string(b), "my-fmt") || !strings.Contains(string(b), " stuck hook") {
		t.Fatalf("hooks: %s", b)
	}
	if msg, err := uninstallStuckHook(file); err != nil || msg != "removed" {
		t.Fatalf("uninstall: %q %v", msg, err)
	}
	b, _ = os.ReadFile(file)
	if strings.Contains(string(b), "stuck hook") || strings.Contains(string(b), "PostToolUseFailure") || !strings.Contains(string(b), "my-fmt") {
		t.Fatalf("after uninstall: %s", b)
	}
}

func TestStuckHookRelaysTheNote(t *testing.T) {
	state := t.TempDir()
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	var seen []agentchat.CLIToolCall
	reply := agentchat.CLIStuckReply{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var c agentchat.CLIToolCall
		_ = json.NewDecoder(r.Body).Decode(&c)
		seen = append(seen, c)
		_ = json.NewEncoder(w).Encode(reply)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	in := `{"session_id":"abc","cwd":"/p","hook_event_name":"PostToolUseFailure","tool_name":"Bash","tool_input":{"command":"go test ./..."},"error":"FAIL x"}`
	var out bytes.Buffer
	t.Setenv("COVEY_CHAT_ID", "")
	if err := stuckHook(state, strings.NewReader(in), &out); err != nil || out.Len() != 0 {
		t.Fatalf("not stuck yet: %q %v", out.String(), err)
	}
	if len(seen) != 1 || !seen[0].Failed || seen[0].Command != "go test ./..." || seen[0].Session != "abc" || seen[0].Output != "FAIL x" {
		t.Fatalf("reported: %+v", seen)
	}
	reply = agentchat.CLIStuckReply{Stuck: &agentchat.Stuck{Count: 3}, Note: "Covey: stop"}
	out.Reset()
	_ = stuckHook(state, strings.NewReader(in), &out)
	var hook struct {
		HookSpecificOutput struct {
			HookEventName     string
			AdditionalContext string
		}
	}
	if json.Unmarshal(out.Bytes(), &hook) != nil || hook.HookSpecificOutput.HookEventName != "PostToolUseFailure" ||
		hook.HookSpecificOutput.AdditionalContext != "Covey: stop" {
		t.Fatalf("hook output: %q", out.String())
	}
	// Covey's own chats are watched by the agent: the hook stays out.
	t.Setenv("COVEY_CHAT_ID", "c1")
	n := len(seen)
	out.Reset()
	_ = stuckHook(state, strings.NewReader(in), &out)
	if len(seen) != n || out.Len() != 0 {
		t.Fatal("the hook reported a Covey chat")
	}
	// Without the agent the hook prints nothing and does not fail.
	out.Reset()
	t.Setenv("COVEY_CHAT_ID", "")
	if err := stuckHook(t.TempDir(), strings.NewReader(in), &out); err != nil || out.Len() != 0 {
		t.Fatalf("no agent: %q %v", out.String(), err)
	}
}
