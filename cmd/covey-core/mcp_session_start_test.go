// Tests session_start (lock claim, busy and stale owners, non-project folders, budgets, memories hash), chat_summary's transcript formats and sessions_find.
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"covey/internal/agentchat"
	"covey/internal/toolupdate"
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
	oldProbe := sessionNetProbe
	sessionNetProbe = func(string) toolupdate.Network { return toolupdate.Network{Source: "unknown", Metered: true} }
	t.Cleanup(func() { sessionNetProbe = oldProbe })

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
	if chats := out["recent_chats"].([]map[string]any); len(chats) != 1 || chats[0]["holds_lock"] != true {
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

func TestSessionStartListsDetachedJobs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(home, "@Projects", "media-stack")
	sub := filepath.Join(proj, "scripts")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}

	// Start a real short-lived sleep subprocess so the PID liveness probe marks it running.
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	jobsRoot := filepath.Join(home, ".local", "state", "agent-jobs", "media-stack")
	mk := func(name string, files map[string]string) {
		d := filepath.Join(jobsRoot, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for k, v := range files {
			if err := os.WriteFile(filepath.Join(d, k), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("live-scan", map[string]string{"brief.md": "scan", "pid": strconv.Itoa(cmd.Process.Pid) + "\n"})
	mk("done-bench", map[string]string{"exit": "0\n", "result.md": "ok"})
	mk("bad-build", map[string]string{"exit": "2\n"})
	mk("half-sub", map[string]string{"notes.md": "step 1 done"})

	state := shortState(t)
	fakeChatAPI(t, state)
	e := &mcpEnv{state: state}
	res, err := toolSessionStart(context.Background(), e, map[string]any{"folder": sub, "task": "resume"})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	dj, ok := out["detached_jobs"].(map[string]any)
	if !ok {
		t.Fatalf("missing detached_jobs in session_start: %+v", out)
	}
	if dj["folder"] != jobsRoot {
		t.Fatalf("folder = %v, want %q", dj["folder"], jobsRoot)
	}
	if dj["hint"] == nil {
		t.Fatalf("expected hint when detached jobs exist: %+v", dj)
	}
	jobs, ok := dj["jobs"].([]map[string]any)
	if !ok || len(jobs) != 4 {
		t.Fatalf("jobs = %+v", dj["jobs"])
	}
	wantOrder := []struct {
		name  string
		state string
	}{
		{"live-scan", agentchat.JobRunning},
		{"half-sub", agentchat.JobInterrupted},
		{"bad-build", agentchat.JobFailed},
		{"done-bench", agentchat.JobFinished},
	}
	for i, w := range wantOrder {
		if jobs[i]["name"] != w.name || jobs[i]["state"] != w.state {
			t.Fatalf("job[%d] = %+v, want %s/%s", i, jobs[i], w.name, w.state)
		}
	}
	if jobs[0]["pid"] != cmd.Process.Pid || !strings.Contains(jobs[0]["files"].(string), "brief.md") {
		t.Fatalf("running job metadata: %+v", jobs[0])
	}
	if jobs[2]["exit_code"] != 2 {
		t.Fatalf("failed job exit_code: %+v", jobs[2])
	}
	if !strings.Contains(jobs[3]["files"].(string), "result.md") || jobs[3]["exit_code"] != nil {
		t.Fatalf("finished job metadata: %+v", jobs[3])
	}

	// Old jobs and those past the first few are only counted.
	old := []agentchat.DetachedJob{{Name: "running", State: agentchat.JobRunning, UpdatedUTC: "2020-01-01T00:00:00Z"}}
	for i := range 20 {
		old = append(old, agentchat.DetachedJob{Name: "new", State: agentchat.JobFailed, UpdatedUTC: time.Now().Add(-time.Duration(i) * time.Hour).UTC().Format(time.RFC3339)},
			agentchat.DetachedJob{Name: "old", State: agentchat.JobFinished, UpdatedUTC: "2020-01-01T00:00:00Z"})
	}
	if list, older := currentJobs(old, time.Now()); len(list) != jobsMax || list[0]["name"] != "running" || older != len(old)-jobsMax {
		t.Fatalf("%d jobs, %d older: %+v", len(list), older, list)
	}
	// A project without jobs says nothing about them.
	cleanProj := filepath.Join(home, "@Projects", "empty-proj")
	if err := os.MkdirAll(filepath.Join(cleanProj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err = toolSessionStart(context.Background(), e, map[string]any{"folder": cleanProj, "task": "fresh"})
	if err != nil {
		t.Fatal(err)
	}
	if dj := res.(map[string]any)["detached_jobs"]; dj != nil {
		t.Fatalf("jobs of an empty project: %+v", dj)
	}
}

func TestUserRequestStripsAllCoveyWrappers(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"continue\n\n(Covey handoff: the previous agent...)", "continue"},
		{"continue\n\n(Covey failover: the previous agent...)", "continue"},
		{"next step\n\n(Covey plan: Codex has quota again...)", "next step"},
		{"continue\n\n(Covey loop mode: you get this message...)", "continue"},
		{"[Covey: your previous process ended at 2026-12-25T00:00:00Z (killed) while 1 background task still ran]\n\nplease finish\n\n(Covey: record any new request)", "please finish"},
	}
	for _, tc := range cases {
		if got := userRequest(tc.in); got != tc.want {
			t.Errorf("userRequest(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSessionStartMemoriesBudgetFromChatAndStaleFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, ".afzl-covey")
	_ = os.MkdirAll(filepath.Join(hub, "memories"), 0o700)
	_ = os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte("# Shared\n"), 0o600)
	bigMem := "- 2026-12-25: " + strings.Repeat("m", memoriesBudget+100) + "\n"
	_ = os.WriteFile(filepath.Join(hub, "memories", "MEMORIES.md"), []byte(bigMem), 0o600)

	proj := filepath.Join(home, "@Projects", "demo")
	_ = os.MkdirAll(filepath.Join(proj, ".git"), 0o700)
	state := shortState(t)
	// Write a Covey journal for the previous chat so stale-lock fallback recovers owner_last_turns
	// even when the lock has no chat_path.
	oldJournalDir := filepath.Join(state, "agentchat", "sessions", "oldchat")
	_ = os.MkdirAll(oldJournalDir, 0o700)
	_ = os.WriteFile(filepath.Join(oldJournalDir, "items.jsonl"), []byte(
		`{"id":"u-1","kind":"user","time":1797400000000,"text":"finish auth"}`+"\n"+
			`{"id":"x-1","kind":"text","time":1797400001000,"text":"Started auth."}`+"\n",
	), 0o600)

	set := fakeChatAPI(t, state)
	set("/v1/chat", `{"sessions":[{"id":"oldchat","provider":"claude","status":"idle","cwd":"`+proj+`","updated":1},{"id":"newchat","provider":"codex","from":"oldchat","status":"working","cwd":"`+proj+`","updated":2}]}`)
	set("/v1/chat/sessions/newchat", `{"id":"newchat","provider":"codex","provider_name":"Codex","from":"oldchat","status":"working","cwd":"`+proj+`"}`)
	set("/v1/chat/sessions/newchat/operator", `{"device":"","name":"probook","os":"linux","here":true,"known":true,"hint":"here"}`)
	set("/v1/chat/mode", `{"mode":"attended","source":"settings"}`)
	set("/v1/chat/hub", `{"rules":[{"name":"AGENTS.md","path":"`+filepath.Join(hub, "AGENTS.md")+`"}],"memories":[{"name":"MEMORIES.md","path":"`+filepath.Join(hub, "memories", "MEMORIES.md")+`"}]}`)

	// Seed a stale lock with only covey_chat_id (no chat_path).
	_, lockPath, _ := projectLockPaths(state, proj)
	_ = os.MkdirAll(filepath.Dir(lockPath), 0o700)
	if err := writeProjectLockAtomic(lockPath, &projectLockClaim{
		AgentName: "claude", CoveyChatID: "oldchat", ProjectPath: proj, CreatedUTC: "2026-12-25T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	e := &mcpEnv{state: state, chat: "newchat"}
	res, err := toolSessionStart(context.Background(), e, map[string]any{"folder": proj, "task": "continue"})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	// Verify session.chat.from is exposed.
	sess := out["session"].(map[string]any)
	chat := sess["chat"].(map[string]any)
	if chat["from"] != "oldchat" || !strings.Contains(chat["from_hint"].(string), "oldchat") {
		t.Fatalf("missing from metadata in session.chat: %+v", chat)
	}
	// Verify stale lock fallback recovered owner_last_turns via CoveyChatID.
	lock := out["lock"].(map[string]any)
	turns, ok := lock["owner_last_turns"].([]chatTurn)
	if !ok || len(turns) != 2 || turns[0].Text != "finish auth" {
		t.Fatalf("stale lock fallback turns: %+v", lock)
	}
	// Verify MEMORIES.md over-budget warning is included.
	warnings, _ := out["warnings"].([]string)
	if !strings.Contains(strings.Join(warnings, "\n"), "MEMORIES.md is") {
		t.Fatalf("missing MEMORIES.md budget warning: %v", warnings)
	}
}

func TestMemoryAddDeduplicatesAndWarnsOverBudget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, ".afzl-covey")
	_ = os.MkdirAll(filepath.Join(hub, "memories"), 0o700)
	_ = os.WriteFile(filepath.Join(hub, "AGENTS.md"), []byte("# Shared\n"), 0o600)
	memPath := filepath.Join(hub, "memories", "MEMORIES.md")
	_ = os.WriteFile(memPath, []byte("# Memories\n\n- 2026-12-10: Always use XXH64 for file digests.\n"), 0o600)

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

	// Adding the same fact again (ignoring date prefix and case/spacing) is deduplicated.
	res, err := toolMemoryAdd(ctx, e, map[string]any{"text": "always use  xxh64 for file digests."})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.(map[string]any); r["already_present"] != true {
		t.Fatalf("duplicate not detected: %+v", r)
	}

	// Adding a large entry pushes MEMORIES.md over memoriesBudget and triggers a warning.
	res, err = toolMemoryAdd(ctx, e, map[string]any{"text": strings.Repeat("x", memoriesBudget+50)})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.(map[string]any); r["added"] == nil || !strings.Contains(r["warning"].(string), "MEMORIES.md") {
		t.Fatalf("expected budget warning: %+v", r)
	}
}

func TestSessionStartUsesCoveyFreeWiFiPolicy(t *testing.T) {
	oldProbe := sessionNetProbe
	t.Cleanup(func() { sessionNetProbe = oldProbe })

	state := shortState(t)
	m := &toolupdate.Manager{State: state}
	if err := m.SaveSettings(toolupdate.Settings{FreeWiFi: []string{"T3-Floor-2", "afzl.me"}}); err != nil {
		t.Fatal(err)
	}

	// Connected to afzl.me (marked unmetered in Covey settings): must be unmetered.
	sessionNetProbe = func(string) toolupdate.Network {
		return toolupdate.Network{Online: true, Metered: true, WiFi: true, SSID: "afzl.me", Device: "wlan0", Source: "networkmanager"}
	}
	got := netState(state)
	if got["metered"] != false || got["wifi"] != "afzl.me" || got["rule"] != nil {
		t.Fatalf("afzl.me should be unmetered: %+v", got)
	}

	// Connected to an unlisted Wi-Fi: must be metered with deferral rule.
	sessionNetProbe = func(string) toolupdate.Network {
		return toolupdate.Network{Online: true, Metered: false, WiFi: true, SSID: "cafe-wifi", Device: "wlan0", Source: "networkmanager"}
	}
	got = netState(state)
	if got["metered"] != true || got["wifi"] != "cafe-wifi" || got["rule"] == nil {
		t.Fatalf("unlisted wifi should be metered: %+v", got)
	}

	// meteredCommand add/remove updates the saved list cleanly.
	if err := meteredCommand(state, []string{"add", "cafe-wifi"}); err != nil {
		t.Fatal(err)
	}
	got = netState(state)
	if got["metered"] != false {
		t.Fatalf("after metered add cafe-wifi: %+v", got)
	}
	if err := meteredCommand(state, []string{"remove", "cafe-wifi"}); err != nil {
		t.Fatal(err)
	}
	got = netState(state)
	if got["metered"] != true {
		t.Fatalf("after metered remove cafe-wifi: %+v", got)
	}
}

func TestSessionStartEmptyProjectDirAndAutoLock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := shortState(t)
	_ = fakeChatAPI(t, state)
	e := &mcpEnv{state: state}
	ctx := context.Background()

	// Empty project directory without a task: reports empty_dir and guides claiming.
	emptyProj := filepath.Join(home, "@Projects", "new-portfolio")
	if err := os.MkdirAll(emptyProj, 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := toolSessionStart(ctx, e, map[string]any{"folder": emptyProj})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	lock := out["lock"].(map[string]any)
	if lock["state"] != "empty" || !strings.Contains(lock["message"].(string), "project_lock action=claim") {
		t.Fatalf("empty dir without task: %+v", lock)
	}

	// Empty project directory WITH a task: claims the lock immediately as a new coding project.
	res, err = toolSessionStart(ctx, e, map[string]any{"folder": emptyProj, "task": "build a portfolio site"})
	if err != nil {
		t.Fatal(err)
	}
	out = res.(map[string]any)
	if out["project"].(map[string]any)["coding_project"] != true || out["lock"].(map[string]any)["state"] != "claimed" {
		t.Fatalf("empty dir with task should claim lock: %+v", out)
	}

	// A second empty dir started without a task auto-claims on session_status once package.json appears.
	second := filepath.Join(home, "@Projects", "later-app")
	if err := os.MkdirAll(second, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(second)
	if err := os.WriteFile(filepath.Join(second, "package.json"), []byte(`{"name":"later-app"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := toolSessionStatus(ctx, e, nil)
	if err != nil {
		t.Fatal(err)
	}
	claimed, _ := st.(map[string]any)["project_lock_claimed"].(map[string]any)
	if claimed == nil || claimed["claimed"] != true || claimed["project"] != second {
		t.Fatalf("expected auto-claim after manifest appeared: %+v", st)
	}

	// After explicitly releasing the lock, session_status must NOT auto-reclaim it.
	if _, err := toolProjectLock(ctx, e, map[string]any{"action": "release", "folder": second}); err != nil {
		t.Fatal(err)
	}
	st2, err := toolSessionStatus(ctx, e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st2.(map[string]any)["project_lock_claimed"] != nil {
		t.Fatalf("should not reclaim after explicit release: %+v", st2)
	}

	// Quick chat temp folders and $HOME remain non-coding projects.
	quick := filepath.Join(os.TempDir(), "chat-id-empty-test")
	_ = os.MkdirAll(quick, 0o700)
	t.Cleanup(func() { _ = os.RemoveAll(quick) })
	qres, err := toolSessionStart(ctx, e, map[string]any{"folder": quick, "task": "quick note"})
	if err != nil {
		t.Fatal(err)
	}
	if qres.(map[string]any)["lock"].(map[string]any)["state"] != "none" {
		t.Fatalf("quick chat dir should not be locked: %+v", qres)
	}
}
