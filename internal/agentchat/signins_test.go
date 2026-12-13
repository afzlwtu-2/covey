// Tests for Covey-held sign-ins: credential-only folders that share the device's agent configuration, the one-time aisw import, the terminal's sign-in, and lending a sign-in to a paired device.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSigninsShareEverythingButCredentials(t *testing.T) {
	m, _ := newTestManager(t)
	home := m.home()
	shared := filepath.Join(home, ".codex")
	writeFile(t, filepath.Join(shared, "AGENTS.md"), "shared rules")
	writeFile(t, filepath.Join(shared, "config.toml"), "[mcp_servers.x]\ncommand = \"x\"\n")
	writeFile(t, filepath.Join(shared, "sessions", "2026", "a.jsonl"), "{}")
	writeFile(t, filepath.Join(shared, "state_5.sqlite"), "db")
	writeFile(t, filepath.Join(shared, "auth.json"), `{"default":true}`)
	writeFile(t, filepath.Join(m.signinDir("codex", "work"), "auth.json"), `{"work":true}`)
	writeFile(t, filepath.Join(m.signinDir("claude", "team"), ".credentials.json"), `{"team":true}`)

	if got := m.coveySignins("codex"); !slices.Equal(got, []string{"work"}) {
		t.Fatalf("codex sign-ins: %v", got)
	}
	p, _ := m.provider("codex")
	ap, release, err := m.prepareAccount(context.Background(), p, "work")
	if err != nil {
		t.Fatal(err)
	}
	release()
	ap.finish()
	dir := m.signinDir("codex", "work")
	if ap.Env["CODEX_HOME"] != dir || ap.Env["CODEX_SQLITE_HOME"] != shared {
		t.Fatalf("env: %v", ap.Env)
	}
	if ap.Terminal[0] != "env" || !slices.Contains(ap.Terminal, "CODEX_HOME="+dir) {
		t.Fatalf("terminal command: %v", ap.Terminal)
	}
	for _, name := range []string{"AGENTS.md", "config.toml", "sessions"} {
		if target, err := os.Readlink(filepath.Join(dir, name)); err != nil || target != filepath.Join(shared, name) {
			t.Fatalf("%s is not shared: %q %v", name, target, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "state_5.sqlite")); err == nil {
		t.Fatal("a database was linked (it is shared through CODEX_SQLITE_HOME)")
	}
	if got := readFile(t, filepath.Join(dir, "auth.json")); got != `{"work":true}` {
		t.Fatalf("the sign-in's credentials changed: %s", got)
	}

	// Codex replaced the link with its own copy (a project was trusted): the change reaches
	// the shared file and the link comes back.
	cfg := filepath.Join(dir, "config.toml")
	_ = os.Remove(cfg)
	writeFile(t, cfg, "trusted = true\n")
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(cfg, later, later)
	if _, err := m.signinEnv("codex", "work"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(shared, "config.toml")); got != "trusted = true\n" {
		t.Fatalf("shared config: %q", got)
	}
	if fi, _ := os.Lstat(cfg); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("config.toml was not linked again")
	}

	// Claude Code moves only its credentials: CLAUDE.md, MCP servers and memories stay in ~/.claude.
	p, _ = m.provider("claude")
	ap, release, err = m.prepareAccount(context.Background(), p, "team")
	if err != nil {
		t.Fatal(err)
	}
	release()
	ap.finish()
	if ap.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"] != m.signinDir("claude", "team") || ap.Env["CLAUDE_CONFIG_DIR"] != "" {
		t.Fatalf("claude env: %v", ap.Env)
	}
	if ap.Env["HOME"] != "" {
		t.Fatal("HOME changed")
	}
	if _, _, err := m.prepareAccount(context.Background(), p, "nobody"); err == nil {
		t.Fatal("an unknown sign-in ran")
	}

	writeFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"default":true}`)
	accts := m.accountList(context.Background())
	var names []string
	for _, a := range accts {
		names = append(names, a.Provider+"/"+a.Account)
		if a.Account == "work" && (!a.Covey || !a.CanTerminal || !a.Lendable) {
			t.Fatalf("account: %+v", a)
		}
	}
	for _, want := range []string{"codex/", "codex/work", "claude/", "claude/team"} {
		if !slices.Contains(names, want) {
			t.Fatalf("accounts %v miss %s", names, want)
		}
	}

	if err := m.RemoveSignin("codex", "work"); err != nil {
		t.Fatal(err)
	}
	if m.isCoveySignin("codex", "work") || readFile(t, filepath.Join(shared, "AGENTS.md")) != "shared rules" {
		t.Fatal("signing out removed the wrong things")
	}
}

func TestImportAiswAndTerminalChoice(t *testing.T) {
	m, state := newTestManager(t)
	home := m.home()
	aisw := filepath.Join(home, ".aisw")
	writeFile(t, filepath.Join(aisw, "profiles", "codex", "gem", "auth.json"), `{"gem":1}`)
	writeFile(t, filepath.Join(aisw, "profiles", "codex", "gem", "sessions", "2026", "12", "r-1.jsonl"), "one")
	writeFile(t, filepath.Join(aisw, "profiles", "codex", "gem", "sessions", "2026", "12", "same.jsonl"), "aisw copy")
	writeFile(t, filepath.Join(aisw, "profiles", "codex", "empty", "config.toml"), "")
	writeFile(t, filepath.Join(aisw, "profiles", "antigravity", "g1", "keyring.json"), `{"service":"gemini","account":"antigravity"}`)
	writeFile(t, filepath.Join(aisw, "profiles", "antigravity", "g1", "keyring-secret.json"), `{"token":"t"}`)
	writeFile(t, filepath.Join(aisw, "config.json"), `{"active":{"codex":"gem","antigravity":"g1","claude":null}}`)
	writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "same.jsonl"), "codex copy")
	if err := os.MkdirAll(filepath.Join(home, ".config", "fish", "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}

	r, err := m.ImportAisw()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Imported, []string{"agy/g1", "codex/gem"}) || r.Sessions != 1 {
		t.Fatalf("import: %+v", r)
	}
	if got := readFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "same.jsonl")); got != "codex copy" {
		t.Fatalf("a transcript was overwritten: %q", got)
	}
	if !m.isCoveySignin("codex", "gem") || m.isCoveySignin("codex", "empty") || !m.isCoveySignin("agy", "g1") {
		t.Fatal("imported sign-ins are missing")
	}
	if it, ok := m.agySecret("g1"); !ok || string(it.Value) != `{"token":"t"}` || it.Attributes["service"] != "gemini" {
		t.Fatalf("agy keyring item: %+v", it)
	}
	if got := m.terminalChoice(); got["codex"] != "gem" || got["agy"] != "" {
		t.Fatalf("terminal choice: %v", got)
	}
	fish := filepath.Join(home, ".config", "fish", "conf.d", "covey-signins.fish")
	if body := readFile(t, fish); !strings.Contains(body, "set -gx CODEX_HOME '"+m.signinDir("codex", "gem")+"'") {
		t.Fatalf("fish drop-in: %s", body)
	}

	// A second import keeps what Covey holds, even after aisw changed.
	writeFile(t, filepath.Join(aisw, "profiles", "codex", "gem", "auth.json"), `{"gem":2}`)
	if r, err = m.ImportAisw(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(m.signinDir("codex", "gem"), "auth.json")); got != `{"gem":1}` {
		t.Fatalf("re-import overwrote a sign-in: %s %+v", got, r)
	}
	if _, err := os.Stat(filepath.Join(state, "agentchat", "signins", "aisw-import.json")); err != nil {
		t.Fatal("no import record")
	}

	// Back to the default: the drop-ins go.
	if err := m.UseInTerminal("codex", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fish); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the fish drop-in stayed")
	}
	if err := m.UseInTerminal("codex", "nobody"); err == nil {
		t.Fatal("an unknown sign-in became the terminal's")
	}
}

// peerJSONTo returns a PeerJSON that serves requests from the device "from" with lender's API.
func peerJSONTo(lender *Manager, from string) func(context.Context, string, string, string, any, any) error {
	h := lender.Handler()
	return func(_ context.Context, _ string, method, path string, in, out any) error {
		b, _ := json.Marshal(in)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set(PeerHeader, from)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			var e struct{ Message string }
			_ = json.Unmarshal(rec.Body.Bytes(), &e)
			return errors.New(e.Message)
		}
		return json.Unmarshal(rec.Body.Bytes(), out)
	}
}

func TestLendSigninToPairedDevice(t *testing.T) {
	lender, _ := newTestManager(t)
	borrower, _ := newTestManager(t)
	other, _ := newTestManager(t)
	lender.PeerName = func(id string) string { return map[string]string{"B": "vivo", "C": "poco"}[id] }
	cred := filepath.Join(lender.signinDir("claude", "max"), ".credentials.json")
	writeFile(t, cred, `{"v":1}`)
	if err := lender.SaveSettings(Settings{Lend: []string{"claude/max"}}); err != nil {
		t.Fatal(err)
	}
	if got := lender.Lendables(); len(got) != 1 || got[0].Name != "max" || got[0].LentTo != "" {
		t.Fatalf("lendable: %+v", got)
	}
	b := Borrow{Provider: "claude", Name: "max", Peer: "A", PeerName: "laptop", Local: "max-laptop"}
	if err := borrower.SaveSettings(Settings{Borrow: []Borrow{b}}); err != nil {
		t.Fatal(err)
	}
	borrower.PeerJSON = peerJSONTo(lender, "B")
	other.PeerJSON = peerJSONTo(lender, "C")

	p, _ := borrower.provider("claude")
	ap, release, err := borrower.prepareAccount(context.Background(), p, "max-laptop")
	if err != nil {
		t.Fatal(err)
	}
	release()
	dir := ap.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"]
	if got := readFile(t, filepath.Join(dir, ".credentials.json")); got != `{"v":1}` {
		t.Fatalf("borrowed credentials: %s", got)
	}
	if to := lender.lentTo("claude", "max"); to != "vivo" {
		t.Fatalf("lent to %q", to)
	}
	lp, _ := lender.provider("claude")
	if _, _, err := lender.prepareAccount(context.Background(), lp, "max"); err == nil || !strings.Contains(err.Error(), "lent to vivo") {
		t.Fatalf("the lender ran a lent sign-in: %v", err)
	}
	if err := other.SaveSettings(Settings{Borrow: []Borrow{b}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := other.prepareAccount(context.Background(), p, "max-laptop"); err == nil || !strings.Contains(err.Error(), "lent to vivo") {
		t.Fatalf("a second device borrowed it at once: %v", err)
	}
	for _, a := range borrower.accountList(context.Background()) {
		if a.Account == "max-laptop" && (a.BorrowedFrom != "laptop" || a.CanWarmup || a.Covey) {
			t.Fatalf("borrowed account: %+v", a)
		}
	}

	// The borrower's agent refreshed the token: the next renewal sends it to the lender.
	writeFile(t, filepath.Join(dir, ".credentials.json"), `{"v":2}`)
	borrower.tendBorrows(context.Background())
	if got := readFile(t, cred); got != `{"v":2}` {
		t.Fatalf("lender's copy after renewal: %s", got)
	}

	// Idle: it goes back with the latest copy, and the borrower keeps none.
	old := borrowIdle
	borrowIdle = 0
	defer func() { borrowIdle = old }()
	writeFile(t, filepath.Join(dir, ".credentials.json"), `{"v":3}`)
	borrower.tendBorrows(context.Background())
	if got := readFile(t, cred); got != `{"v":3}` || lender.lentTo("claude", "max") != "" {
		t.Fatalf("after return: %s, lent to %q", got, lender.lentTo("claude", "max"))
	}
	if _, err := os.Stat(filepath.Join(dir, ".credentials.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the borrower kept the credentials")
	}

	// Taking it back ends the lease; the borrower's next renewal finds it gone.
	if _, _, err := other.prepareAccount(context.Background(), p, "max-laptop"); err != nil {
		t.Fatal(err)
	}
	if err := lender.TakeBack("claude", "max"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(other.borrowDir(b), ".credentials.json"), `{"v":4}`)
	borrowIdle = time.Hour
	other.tendBorrows(context.Background())
	if _, err := os.Stat(filepath.Join(other.borrowDir(b), ".credentials.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a taken-back sign-in stayed on the borrower")
	}
	if got := readFile(t, cred); got != `{"v":3}` {
		t.Fatalf("a lapsed borrower wrote the lender's copy: %s", got)
	}

	// Only paired devices borrow, and only what is lent.
	if _, err := lender.Lend("claude", "max", "", "", LendRequest{Action: "take"}); err == nil {
		t.Fatal("a local request borrowed")
	}
	if _, err := lender.Lend("codex", "max", "B", "vivo", LendRequest{Action: "take"}); err == nil {
		t.Fatal("a sign-in not lent was borrowed")
	}
	req := httptest.NewRequest(http.MethodDelete, Prefix+"/signins/claude/max/lease", nil)
	req.Header.Set(PeerHeader, "B")
	rec := httptest.NewRecorder()
	lender.Handler().ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatal("a paired device took the lender's sign-in back")
	}
}

func TestClaudeAndCodexSignInFromCovey(t *testing.T) {
	bin := t.TempDir()
	claude := `#!/bin/sh
[ "$1 $2" = "auth login" ] || exit 2
[ -n "$CLAUDE_SECURESTORAGE_CONFIG_DIR" ] && [ -z "$CLAUDE_CONFIG_DIR" ] || exit 3
printf 'Opening browser to sign in…\nIf the browser did not open, visit:\n\033]8;;https://claude.ai/oauth/authorize?code=true&state=s\007https://claude.ai/oauth/authorize?code=true&state=s\033]8;;\007\nPaste code here if prompted > '
read code
[ "$code" = "abc#s" ] || { echo "Invalid code"; exit 1; }
printf '{"claudeAiOauth":{}}' > "$CLAUDE_SECURESTORAGE_CONFIG_DIR/.credentials.json"
echo "Login successful."
`
	codex := `#!/bin/sh
[ "$1 $2" = "login --device-auth" ] || exit 2
[ "$CODEX_SQLITE_HOME" = "$HOME/.codex" ] || exit 3
[ -L "$CODEX_HOME/AGENTS.md" ] || exit 4
printf '1. Open this link\n   \033[94mhttps://auth.openai.com/codex/device\033[0m\n2. Enter this one-time code\n   \033[94mABCD-12345\033[0m\n'
sleep 1
printf '{"tokens":{}}' > "$CODEX_HOME/auth.json"
echo "Successfully logged in"
`
	writeFile(t, filepath.Join(bin, "claude"), claude)
	writeFile(t, filepath.Join(bin, "codex"), codex)
	_ = os.Chmod(filepath.Join(bin, "claude"), 0o755)
	_ = os.Chmod(filepath.Join(bin, "codex"), 0o755)
	state, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, ".codex", "AGENTS.md"), "rules")
	prov := []Provider{
		{ID: "claude", Name: "Claude Code", Protocol: ProtoClaude, Command: []string{filepath.Join(bin, "claude")}},
		{ID: "codex", Name: "Codex", Protocol: ProtoCodex, Command: []string{filepath.Join(bin, "codex")}},
	}
	b, _ := json.Marshal(prov)
	writeFile(t, CustomProvidersFile(state), string(b))
	m := NewManager(state, &Launcher{Env: func() []string { return []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home} }})
	ctx := context.Background()

	l, err := m.StartSignin(ctx, "claude", "team", false)
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://claude.ai/oauth/authorize?code=true&state=s" || !l.NeedsCode {
		t.Fatalf("claude sign-in: %+v", l)
	}
	if _, err := m.FinishAgyLogin(ctx, l.ID, "abc#s"); err != nil {
		t.Fatal(err)
	}
	if !m.isCoveySignin("claude", "team") {
		t.Fatal("claude sign-in not stored")
	}
	if _, err := m.StartSignin(ctx, "claude", "team", false); err == nil {
		t.Fatal("signed in twice under one name")
	}
	// Signing in again replaces the credentials; a failed attempt keeps the old ones.
	l, err = m.StartSignin(ctx, "claude", "team", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.FinishAgyLogin(ctx, l.ID, "wrong#s"); err == nil {
		t.Fatal("a wrong code signed in")
	}
	if !m.isCoveySignin("claude", "team") {
		t.Fatal("a failed sign-in-again lost the old credentials")
	}
	if _, err := m.StartSignin(ctx, "claude", "nobody", true); err == nil {
		t.Fatal("signed in again to a sign-in that does not exist")
	}

	l, err = m.StartSignin(ctx, "codex", "work", false)
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://auth.openai.com/codex/device" || l.Code != "ABCD-12345" || l.NeedsCode {
		t.Fatalf("codex sign-in: %+v", l)
	}
	if _, err := m.FinishAgyLogin(ctx, l.ID, ""); err != nil {
		t.Fatal(err)
	}
	if !m.isCoveySignin("codex", "work") {
		t.Fatal("codex sign-in not stored")
	}

	// A cancelled sign-in leaves no folder behind.
	l, err = m.StartSignin(ctx, "claude", "gone", false)
	if err != nil {
		t.Fatal(err)
	}
	m.CancelAgyLogin(l.ID)
	if _, err := os.Stat(m.signinDir("claude", "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cancelled sign-in left its folder")
	}
}

// The working line counts the running turn's output tokens: Claude's per message as they
// stream, Codex's from its running totals.
func TestTurnTokensWhileWorking(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x", Usage: &Usage{OutputTokens: 100}})
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}}
	feed := func(line string) {
		var l claudeLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		d.handle(l)
	}
	s.setStatus(StatusWorking, "")
	feed(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"text","text":"a"}],"usage":{"output_tokens":40}}}`)
	feed(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"text","text":"a2"}],"usage":{"output_tokens":60}}}`)
	feed(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m2","content":[{"type":"text","text":"b"}],"usage":{"output_tokens":25}}}`)
	if got := s.Info().TurnTokens; got != 85 {
		t.Fatalf("turn tokens while working: %d", got)
	}
	feed(`{"type":"result","subtype":"success","result":"ok","usage":{"output_tokens":90}}`)
	if got := s.Info().TurnTokens; got != 90 {
		t.Fatalf("turn tokens after the result: %d", got)
	}
	// The next turn starts from zero; a running total (Codex) counts from the turn's start.
	s.setStatus(StatusIdle, "")
	s.setStatus(StatusWorking, "")
	if got := s.Info().TurnTokens; got != 0 {
		t.Fatalf("a new turn starts at %d", got)
	}
	s.update(func(i *Info) { i.Usage.OutputTokens = 190 + 12 })
	if got := s.Info().TurnTokens; got != 12 {
		t.Fatalf("running total: %d", got)
	}
}

// A long thought counts up while it streams (about four characters a token), and the message's
// reported tokens take over once it is complete.
func TestClaudeTokensCountWhileStreaming(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x", Usage: &Usage{}})
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}, blocks: map[int]string{}, streamed: map[string]bool{}}
	feed := func(line string) {
		var l claudeLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		d.handle(l)
	}
	s.setStatus(StatusWorking, "")
	feed(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"m1"}}}`)
	feed(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}}`)
	chunk := strings.Repeat("x", 400)
	for range 5 {
		feed(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"` + chunk + `"}}}`)
	}
	if got := s.Info().TurnTokens; got != 500 {
		t.Fatalf("tokens while thinking: %d", got)
	}
	feed(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"text","text":"a"}],"usage":{"output_tokens":620}}}`)
	if got := s.Info().TurnTokens; got != 620 {
		t.Fatalf("tokens once the message is complete: %d", got)
	}
}

// sentLines records what a driver writes to the agent.
type sentLines struct{ ch chan string }

func (w sentLines) Write(b []byte) (int, error) { w.ch <- string(b); return len(b), nil }
func (w sentLines) Close() error                { return nil }

// Claude's retries of a failed API request show in the chat; with no connection at all Covey
// ends the turn after a few, with an error its automatic retry and Retry now act on.
func TestClaudeRetriesWithoutConnectionEndTheTurn(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x", Usage: &Usage{}})
	sent := sentLines{ch: make(chan string, 4)}
	d := &claudeDriver{m: m, s: s, p: Provider{ID: "claude"}, stdin: sent, closed: make(chan struct{}),
		waiting: map[string]chan claudeControl{}, blocks: map[int]string{}, streamed: map[string]bool{}}
	feed := func(line string) {
		var l claudeLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		d.handle(l)
	}
	s.setStatus(StatusWorking, "")
	feed(`{"type":"system","subtype":"api_retry","attempt":1,"max_retries":10,"retry_delay_ms":600,"error_status":529,"error":"server_error"}`)
	if i := s.Info(); i.AgentRetry != 1 || i.AgentRetryMax != 10 || i.AgentRetryWhy != "overloaded (529)" || i.AgentRetryAt == 0 {
		t.Fatalf("overloaded retry: %+v", i)
	}
	feed(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"m1"}}}`)
	if s.Info().AgentRetry != 0 {
		t.Fatal("the retry stayed after the reply streamed again")
	}
	for n := 1; n <= 3; n++ {
		feed(`{"type":"system","subtype":"api_retry","attempt":` + fmt.Sprint(n) + `,"max_retries":10,"retry_delay_ms":1000,"error_status":null,"error":"unknown"}`)
		if n < 3 && len(sent.ch) > 0 {
			t.Fatalf("interrupted after %d tries", n)
		}
	}
	if i := s.Info(); i.AgentRetryWhy != "no connection" || i.AgentRetry != 3 {
		t.Fatalf("offline retry: %+v", i)
	}
	select {
	case line := <-sent.ch:
		if !strings.Contains(line, `"interrupt"`) {
			t.Fatalf("sent %s", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the turn was not interrupted")
	}
	feed(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	i := s.Info()
	if i.AgentRetry != 0 || i.Status != StatusIdle {
		t.Fatalf("after the turn: %+v", i)
	}
	if !isTransientError("Connection lost: Claude's API could not be reached (3 tries)") {
		t.Fatal("the connection error is not retried automatically")
	}
	found := false
	for _, it := range s.Events(context.Background(), 0, 0).Items {
		if it.Kind == KindError && strings.Contains(it.Text, "Connection lost") {
			found = true
		}
	}
	if !found {
		t.Fatal("no connection error in the chat")
	}
}
