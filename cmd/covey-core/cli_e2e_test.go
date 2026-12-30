// End-to-end test of CLI sessions: the test binary runs as a fake `claude` (by name, with --dangerously-skip-permissions and a Covey sign-in folder), and under it the real `covey statusline` and MCP tools register the session with a real chat manager, read its status and hold a project lock that counts as live until the process ends.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"covey/internal/agentchat"
)

var ansiRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

// cliTestRole runs one part of the end-to-end test in a child process.
func cliTestRole(role string) int {
	state := os.Getenv("COVEY_TEST_STATE")
	switch role {
	case "agent":
		// The fake agent CLI: runs its helper as a child, the way Claude runs its status line
		// and MCP servers, and passes the output through.
		cmd := exec.Command(os.Getenv("COVEY_TEST_EXE"), "-test.run=^$")
		cmd.Env = append(os.Environ(), "COVEY_TEST_ROLE="+os.Getenv("COVEY_TEST_CHILD"))
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "child:", err)
			return 1
		}
		return 0
	case "statusline":
		fmt.Println(renderStatusline(state, "claude", os.Stdin))
		return 0
	case "program":
		return programTestRole(state)
	case "mcp":
		e := &mcpEnv{state: state}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		st, err := toolSessionStatus(ctx, e, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		lock, err := toolProjectLock(ctx, e, map[string]any{"action": "claim", "task": "e2e"})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		ask, _ := toolAsk(ctx, e, map[string]any{"question": "Which?", "options": []any{"A", "B"}})
		b, _ := json.Marshal(map[string]any{"status": st, "lock": lock, "ask": ask})
		fmt.Println(string(b))
		return 0
	}
	return 2
}

func TestCLISessionEndToEnd(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "covey-cli-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)
	home := t.TempDir()
	prov := []agentchat.Provider{{ID: "claude", Name: "Claude Code", Protocol: agentchat.ProtoClaude, Command: []string{"true"}, Terminal: []string{"claude", "--resume", "{id}"}}}
	b, _ := json.Marshal(prov)
	_ = os.MkdirAll(filepath.Dir(agentchat.CustomProvidersFile(state)), 0o700)
	if err := os.WriteFile(agentchat.CustomProvidersFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	m := agentchat.NewManager(state, &agentchat.Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }})
	m.NoKeeper = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	ln, err := net.Listen("unix", chatSocket(state))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: m.Handler()}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	exe, _ := os.Executable()
	bin := t.TempDir()
	if err := os.Symlink(exe, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	signin := filepath.Join(state, "agentchat", "signins", "claude", "work")
	_ = os.MkdirAll(signin, 0o700)
	project := t.TempDir()
	run := func(child, stdin string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, "claude"), "--dangerously-skip-permissions")
		cmd.Dir = project
		cmd.Env = append(os.Environ(), "COVEY_TEST_ROLE=agent", "COVEY_TEST_CHILD="+child, "COVEY_TEST_EXE="+exe,
			"COVEY_TEST_STATE="+state, "COVEY_CHAT_ID=", "CLAUDE_SECURESTORAGE_CONFIG_DIR="+signin)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", child, err, out)
		}
		return string(out)
	}

	line := run("statusline", `{"session_id":"native-1","model":{"display_name":"Opus"},"workspace":{"current_dir":"`+project+`"}}`)
	plain := ansiRE.ReplaceAllString(line, "")
	if plain != "work · Opus · unattended\n" {
		t.Fatalf("status line %q", plain)
	}
	// The fake agent has exited: its session is gone.
	if list := m.CLISessions(); len(list) != 0 {
		t.Fatalf("ended agent still listed: %+v", list)
	}

	out := run("mcp", "")
	var res struct {
		Status struct {
			Chat        map[string]any `json:"chat"`
			Permissions map[string]any `json:"permissions"`
			Operator    map[string]any `json:"operator"`
		} `json:"status"`
		Lock map[string]any      `json:"lock"`
		Ask  agentchat.AskResult `json:"ask"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:])), &res); err != nil {
		t.Fatalf("mcp output %q: %v", out, err)
	}
	c := res.Status.Chat
	if c["kind"] != "terminal" || c["account"] != "work" || c["folder"] != project || !strings.HasPrefix(fmt.Sprint(c["id"]), agentchat.CLIPrefix) {
		t.Fatalf("session_status chat %+v", c)
	}
	if res.Status.Permissions["configured"] != "yolo" || res.Status.Operator["here"] != true {
		t.Fatalf("session_status %+v", res.Status)
	}
	if res.Lock["claimed"] != true {
		t.Fatalf("lock %+v", res.Lock)
	}
	if res.Ask.State != "answered" || res.Ask.By != "covey" || !strings.HasPrefix(res.Ask.Answer, "A ") {
		t.Fatalf("unattended ask %+v", res.Ask)
	}
	// The claim names the CLI session, whose process has ended: no longer a live owner.
	e := &mcpEnv{state: state}
	_, lockPath, _ := projectLockPaths(state, project)
	claim, err := readProjectLock(lockPath, project)
	if err != nil || claim == nil || !strings.HasPrefix(claim.CoveyChatID, agentchat.CLIPrefix) || claim.AgentName != "claude" {
		t.Fatalf("claim %+v %v", claim, err)
	}
	if active, status := e.lockOwnerActive(context.Background(), claim); active || status != "inactive" {
		t.Fatalf("ended owner: %v %s", active, status)
	}
}
