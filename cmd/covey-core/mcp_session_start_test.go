// Tests session_start (lock claim, busy and stale owners, non-project folders, budgets, memories hash), chat_summary's transcript formats and sessions_find.
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeChatAPI serves canned JSON on the agent's chat socket; set changes a route's reply.
func fakeChatAPI(t *testing.T, state string) (set func(path, body string)) {
	t.Helper()
	var mu sync.Mutex
	routes := map[string]string{"/v1/chat": `{"sessions":[]}`, "/v1/chat/cli": `{"sessions":[]}`, "/v1/chat/history": `{"entries":[]}`}
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		body, ok := routes[r.URL.Path]
		mu.Unlock()
		if !ok {
			http.Error(w, `{"code":"not_found","message":"not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return func(path, body string) {
		mu.Lock()
		routes[path] = body
		mu.Unlock()
	}
}

func shortState(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cvs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestSessionStartClaimsAndReportsOwners(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, ".afzl-covey")
	_ = os.MkdirAll(filepath.Join(hub, "memories"), 0o700)
	_ = os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte("# Shared\n"), 0o600)
	_ = os.WriteFile(filepath.Join(hub, "memories", "MEMORIES.md"), []byte("- 2026-12-16: likes tea\n"), 0o600)
	proj := filepath.Join(home, "@Projects", "app")
	_ = os.MkdirAll(filepath.Join(proj, ".git"), 0o700)
	_ = os.MkdirAll(filepath.Join(proj, "agents"), 0o700)
	_ = os.MkdirAll(filepath.Join(proj, "src"), 0o700)
	progress := "# Progress\n\n## Pending\n\n- Pending: deploy the new API to dubai (in code, not deployed)\n\n## History\n\n" + strings.Repeat("- old line about earlier work\n", 150)
	_ = os.WriteFile(filepath.Join(proj, "PROGRESS.md"), []byte(progress), 0o600)
	_ = os.WriteFile(filepath.Join(proj, "agents", "INDEX.md"), []byte("# Index\n"), 0o600)
	_ = os.WriteFile(filepath.Join(proj, "AGENTS.md"), []byte("rules"), 0o600)

	state := shortState(t)
	set := fakeChatAPI(t, state)
	e := &mcpEnv{state: state}
	ctx := context.Background()
	first := map[string]any{"folder": filepath.Join(proj, "src"), "task": "deploy", "agent_name": "claude", "chat_session_id": "s-1"}

	res, err := toolSessionStart(ctx, e, first)
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	p := out["project"].(map[string]any)
	if p["folder"] != proj || p["coding_project"] != true {
		t.Fatalf("project root from a subfolder: %+v", p)
	}
	lock := out["lock"].(map[string]any)
	if lock["state"] != "claimed" || asClaim(lock["lock"]).Task != "deploy" {
		t.Fatalf("free lock not claimed: %+v", lock)
	}
	prog := p["progress"].(map[string]any)
	if !strings.Contains(prog["head"].(string), "# Progress") || prog["note"] == nil {
		t.Fatalf("progress head: %+v", prog)
	}
	if pend, _ := prog["pending"].([]string); len(pend) != 1 || !strings.Contains(pend[0], "dubai") {
		t.Fatalf("pending lines: %+v", prog["pending"])
	}
	if w, _ := out["warnings"].([]string); len(w) != 1 || !strings.Contains(w[0], "PROGRESS.md") {
		t.Fatalf("budget warnings: %v", out["warnings"])
	}
	mem := out["memories"].(map[string]any)
	if !strings.Contains(mem["text"].(string), "likes tea") {
		t.Fatalf("memories: %+v", mem)
	}
	if out["network"].(map[string]any)["metered"] != true {
		t.Fatal("an unknown network must count as metered")
	}

	// The same memories hash skips the text; claiming again keeps our own lock.
	first["memories_hash"] = mem["xxh64"]
	res, _ = toolSessionStart(ctx, e, first)
	out = res.(map[string]any)
	if m := out["memories"].(map[string]any); m["unchanged"] != true || m["text"] != nil {
		t.Fatalf("unchanged memories resent: %+v", m)
	}
	if out["lock"].(map[string]any)["state"] != "claimed" {
		t.Fatalf("own lock: %+v", out["lock"])
	}

	// Another session while the owner works: busy, never taken over.
	set("/v1/chat", `{"sessions":[{"id":"c1","provider":"claude","native_id":"s-1","status":"working","cwd":"`+proj+`","updated":1}]}`)
	second := map[string]any{"folder": proj, "agent_name": "codex", "chat_session_id": "s-2"}
	res, _ = toolSessionStart(ctx, e, second)
	out = res.(map[string]any)
	if l := out["lock"].(map[string]any); l["state"] != "busy" || asClaim(l["lock"]).ChatSessionID != "s-1" {
		t.Fatalf("busy owner: %+v", l)
	}
	if chats := out["recent_chats"].([]recentProjectChat); len(chats) != 1 || !chats[0].HoldsLock {
		t.Fatalf("recent chats should mark the lock holder: %+v", chats)
	}

	// The owner stopped: stale, and the caller decides on takeover itself.
	set("/v1/chat", `{"sessions":[{"id":"c1","provider":"claude","native_id":"s-1","status":"idle","cwd":"`+proj+`","updated":1}]}`)
	res, _ = toolSessionStart(ctx, e, second)
	if l := res.(map[string]any)["lock"].(map[string]any); l["state"] != "stale" {
		t.Fatalf("stale owner: %+v", l)
	}

	// Outside a project nothing is claimed.
	res, _ = toolSessionStart(ctx, e, map[string]any{"folder": home})
	if l := res.(map[string]any)["lock"].(map[string]any); l["state"] != "none" {
		t.Fatalf("home is not a project: %+v", l)
	}
}

func TestProjectLockTakeoverNeedsAVerifiableOwner(t *testing.T) {
	state := shortState(t)
	project := t.TempDir()
	e := &mcpEnv{state: state}
	ctx := context.Background()
	if _, err := toolProjectLock(ctx, e, map[string]any{"action": "claim", "folder": project, "agent_name": "a", "chat_session_id": "one"}); err != nil {
		t.Fatal(err)
	}
	// No Covey agent answers: the owner is ambiguous, so takeover is refused.
	if _, err := toolProjectLock(ctx, e, map[string]any{"action": "takeover", "folder": project, "agent_name": "b", "chat_session_id": "two"}); err == nil {
		t.Fatal("takeover of an unverifiable owner must fail")
	}
	fakeChatAPI(t, state)
	if _, err := toolProjectLock(ctx, e, map[string]any{"action": "takeover", "folder": project, "agent_name": "b", "chat_session_id": "two"}); err != nil {
		t.Fatalf("takeover of an inactive owner: %v", err)
	}
}

func TestTranscriptTurnsReadsEveryFormat(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]string{
		"claude": {
			`{"type":"user","uuid":"u1","timestamp":"2026-12-16T05:00:00Z","message":{"content":"deploy to dubai"}}`,
			`{"type":"assistant","uuid":"a1","timestamp":"2026-12-16T05:00:01Z","message":{"content":[{"type":"text","text":"Starting."},{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`,
			`{"type":"user","uuid":"u2","timestamp":"2026-12-16T05:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
			`{"type":"user","uuid":"u3","isMeta":true,"message":{"content":"<system-reminder>x</system-reminder>"}}`,
			`{"type":"assistant","uuid":"a2","timestamp":"2026-12-16T05:00:03Z","message":{"content":[{"type":"text","text":"Deployed."}]}}`,
		},
		"codex": {
			`{"timestamp":"2026-12-16T05:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /x"}]}}`,
			`{"timestamp":"2026-12-16T05:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"deploy to dubai"}]}}`,
			`{"timestamp":"2026-12-16T05:00:01Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Starting."}]}}`,
			`{"timestamp":"2026-12-16T05:00:03Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Deployed."}]}}`,
		},
		"qwen": {
			`{"uuid":"q0","type":"system","provenance":"system","timestamp":"2026-12-16T05:00:00Z","message":{"role":"user","parts":[{"text":"<system-reminder>"}]}}`,
			`{"uuid":"q1","type":"user","provenance":"real_user","timestamp":"2026-12-16T05:00:00Z","message":{"role":"user","parts":[{"text":"deploy to dubai"}]}}`,
			`{"uuid":"q2","type":"assistant","provenance":"assistant_output","timestamp":"2026-12-16T05:00:01Z","message":{"role":"model","parts":[{"text":"thinking","thought":true},{"text":"Starting."}]}}`,
			`{"uuid":"q3","type":"assistant","provenance":"assistant_output","timestamp":"2026-12-16T05:00:03Z","message":{"role":"model","parts":[{"text":"Deployed."}]}}`,
		},
		"agy": {
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-16T05:00:00Z","content":"<USER_REQUEST>\ndeploy to dubai\n\n(Covey: the owner is operating this chat)\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-12-16T05:00:01Z","tool_calls":[]}`,
			`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-12-16T05:00:03Z","content":"Deployed."}`,
		},
		"covey": {
			`{"id":"u-1","kind":"user","time":1797400000000,"text":"deploy to dubai"}`,
			`{"id":"x-1","kind":"text","time":1797400001000,"text":"Depl"}`,
			`{"id":"x-1","kind":"text","time":1797400002000,"text":"Deployed."}`,
			`{"id":"t-1","kind":"tool","time":1797400003000}`,
		},
	}
	for name, lines := range cases {
		p := filepath.Join(dir, name+".jsonl")
		_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
		turns, err := transcriptTurns(p)
		if err != nil {
			t.Fatal(err)
		}
		if len(turns) != 2 || turns[0].Role != "user" || turns[0].Text != "deploy to dubai" || turns[1].Role != "agent" || turns[1].Text != "Deployed." {
			b, _ := json.Marshal(turns)
			t.Errorf("%s: %s", name, b)
		}
		req, reply, open := lastExchange(turns, 100)
		if req != "deploy to dubai" || reply != "Deployed." || open {
			t.Errorf("%s: last exchange %q %q %v", name, req, reply, open)
		}
	}
	// A request without a reply is an open turn.
	_, _, open := lastExchange([]chatTurn{{Role: "agent", Text: "a"}, {Role: "user", Text: "b"}}, 100)
	if !open {
		t.Fatal("open turn not reported")
	}
}

func TestChatTranscriptRefusesOtherFiles(t *testing.T) {
	e := &mcpEnv{state: shortState(t)}
	for _, id := range []string{"/etc/passwd", "/tmp/x.jsonl", "../x"} {
		if _, err := e.chatTranscript(context.Background(), id); err == nil {
			t.Errorf("%s accepted", id)
		}
	}
}

func TestSessionsFind(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "nextcloud-update"), 0o700)
	_ = os.WriteFile(filepath.Join(root, "nextcloud-update", "SESSION.md"), []byte("# Nextcloud\n\n| Field | Value |\n|---|---|\n| session_name | Nextcloud update |\n| resume | `cd ~ && claude --resume abc` |\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(root, "phones"), 0o700)
	_ = os.WriteFile(filepath.Join(root, "phones", "SESSION.md"), []byte("# phones\n- session_name: Phone rules\n- resume: cd ~ && codex resume xyz\n"), 0o600)
	all := findResumeSessions(root, "")
	if len(all) != 2 {
		t.Fatalf("all: %+v", all)
	}
	hits := findResumeSessions(root, "NEXTCLOUD")
	if len(hits) != 1 || hits[0].Resume != "cd ~ && claude --resume abc" || hits[0].Fields["session_name"] != "Nextcloud update" {
		t.Fatalf("query: %+v", hits)
	}
	if hits := findResumeSessions(root, "phone rules"); len(hits) != 1 || hits[0].Resume != "cd ~ && codex resume xyz" {
		t.Fatalf("bullets: %+v", hits)
	}
}

func TestSessionStartRulesSizeBudgets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, ".afzl-covey")
	_ = os.MkdirAll(hub, 0o700)
	_ = os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte(strings.Repeat("g", sharedRulesBudget+100)), 0o600)
	proj := filepath.Join(home, "@Projects", "big")
	_ = os.MkdirAll(filepath.Join(proj, ".git"), 0o700)
	_ = os.WriteFile(filepath.Join(proj, "AGENTS.md"), []byte(strings.Repeat("p", combinedRulesBudget)), 0o600)

	state := shortState(t)
	set := fakeChatAPI(t, state)
	set("/v1/chat/hub", `{"rules":[{"name":"AGENTS.md","path":"`+filepath.Join(hub, "AGENTS.md")+`"}]}`)
	e := &mcpEnv{state: state}
	res, err := toolSessionStart(context.Background(), e, map[string]any{"folder": proj, "task": "check"})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	rules := out["rules"].(map[string]any)
	if rules["shared_bytes"].(int64) <= sharedRulesBudget || rules["total_bytes"].(int64) <= combinedRulesBudget {
		t.Fatalf("unexpected rule bytes: %+v", rules)
	}
	warnings, _ := out["warnings"].([]string)
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{"shared AGENTS.md", "AGENTS.md is", "combined rules use"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing warning %q in:\n%s", want, joined)
		}
	}
}
