// Tests for the MCP registry: seeding from agent configs, surgical JSON/TOML edits that keep the agents' own keys, secret wrapping, removal and backups.
package mcpreg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

const claudeJSON = `{
  "numStartups": 12,
  "projects": {
    "/x": {
      "mcpServers": {"inner": {"command": "keep-me"}}
    }
  },
  "mcpServers": {
    "flutter": {
      "type": "stdio",
      "command": "dart",
      "args": ["mcp-server"],
      "env": {}
    },
    "docs": {
      "type": "http",
      "url": "https://docs.example/mcp"
    }
  },
  "tail": true
}
`

const qwenJSON = `{
  "theme": "dark",
  "mcpServers": {
    "flutter": {"command": "dart", "args": ["mcp-server"], "trust": true},
    "docs": {"httpUrl": "https://docs.example/mcp", "trust": true}
  }
}
`

const codexTOML = `model = "gpt"
# my comment
[tui]
status_line = ["a"]

[mcp_servers.flutter]
command = "dart"
args = ["mcp-server", "--other"]
startup_timeout_sec = 30

[mcp_servers.flutter.env]
PATH = "/bin"

[mcp_servers.docs]
url = "https://docs.example/mcp"

[projects."/home/x"]
trust_level = "trusted"
`

func setup(t *testing.T) Options {
	t.Helper()
	home := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude.json", claudeJSON)
	write(".qwen/settings.json", qwenJSON)
	write(".codex/config.toml", codexTOML)
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	return Options{Home: home, Hub: filepath.Join(home, ".afzl-covey"), Now: func() time.Time { return now }}
}

func read(t *testing.T, o Options, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(o.Home, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSeedAndNoOpApply(t *testing.T) {
	o := setup(t)
	r, err := Ensure(o)
	if err != nil {
		t.Fatal(err)
	}
	f := r.Servers["flutter"]
	if !f.Agents["claude"] || !f.Agents["qwen"] || !f.Agents["codex"] {
		t.Fatalf("flutter agents %+v", f.Agents)
	}
	// Codex passes another argument and an env: it keeps its own definition.
	if _, ok := f.Override["codex"]; !ok || len(f.Override) != 1 {
		t.Fatalf("override %+v", f.Override)
	}
	if d := r.Servers["docs"]; d.Type != "http" || len(d.Override) != 0 {
		t.Fatalf("docs %+v", d)
	}
	p, err := MakePlan(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Changes) != 0 || len(p.Errors) != 0 {
		t.Fatalf("seeded registry should match: %+v", p)
	}
	res, err := Apply(o)
	if err != nil || len(res.Written) != 0 {
		t.Fatalf("apply %v %+v", err, res)
	}
	if read(t, o, ".claude.json") != claudeJSON || read(t, o, ".codex/config.toml") != codexTOML {
		t.Fatal("a no-op apply changed a config")
	}
}

func TestAddChangeRemoveKeepsTheRest(t *testing.T) {
	o := setup(t)
	r, _ := Ensure(o)
	r.Servers["tool"] = Server{Def: Def{Command: "/usr/bin/tool", Args: []string{"serve"}, SecretEnv: "tool/env"},
		Agents: map[string]bool{"claude": true, "codex": true, "qwen": true}}
	docs := r.Servers["docs"]
	docs.Removed = true
	r.Servers["docs"] = docs
	fl := r.Servers["flutter"]
	fl.Args = []string{"mcp-server", "--new"}
	fl.Agents["qwen"] = false
	r.Servers["flutter"] = fl
	if err := Save(o.Hub, r); err != nil {
		t.Fatal(err)
	}
	p, _ := MakePlan(o)
	ops := map[string]string{}
	for _, c := range p.Changes {
		ops[c.Target+"/"+c.Server] = c.Op
	}
	want := map[string]string{"claude/tool": "add", "codex/tool": "add", "qwen/tool": "add",
		"claude/docs": "remove", "codex/docs": "remove", "qwen/docs": "remove",
		"claude/flutter": "change", "qwen/flutter": "remove"}
	for k, v := range want {
		if ops[k] != v {
			t.Errorf("%s: %q, want %q (all %v)", k, ops[k], v, ops)
		}
	}
	if len(ops) != len(want) {
		t.Errorf("extra changes %v", ops)
	}
	res, err := Apply(o)
	if err != nil || len(res.Errors) != 0 || len(res.Written) != 3 {
		t.Fatalf("apply %v %+v", err, res)
	}
	if len(res.Changes) != 0 {
		t.Fatalf("after apply the plan should be empty: %+v", res.Changes)
	}

	// Claude: everything but mcpServers is byte-identical; the project's servers stay.
	c := read(t, o, ".claude.json")
	if !strings.HasPrefix(c, claudeJSON[:strings.Index(claudeJSON, `  "mcpServers": {`+"\n    \"flutter")]) || !strings.HasSuffix(c, ",\n  \"tail\": true\n}\n") {
		t.Fatalf("claude config outside mcpServers changed:\n%s", c)
	}
	var cj struct {
		MCP map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(c), &cj); err != nil {
		t.Fatal(err)
	}
	if _, ok := cj.MCP["docs"]; ok {
		t.Fatal("docs not removed from claude")
	}
	tool := cj.MCP["tool"]
	if tool["command"] != "covey" || strings.Join(toStrings(tool["args"]), " ") != "secret env tool/env -- /usr/bin/tool serve" {
		t.Fatalf("tool not wrapped: %v", tool)
	}

	// Qwen: flutter removed, docs removed, tool added; theme stays.
	q := read(t, o, ".qwen/settings.json")
	if !strings.Contains(q, `"theme": "dark"`) || strings.Contains(q, "flutter") || !strings.Contains(q, `"tool"`) {
		t.Fatalf("qwen:\n%s", q)
	}

	// Codex: its own flutter override stays (only the shared definition changed), its
	// startup_timeout_sec stays, docs is gone, tool appended, other tables untouched.
	x := read(t, o, ".codex/config.toml")
	var doc map[string]any
	if _, err := toml.Decode(x, &doc); err != nil {
		t.Fatalf("codex toml: %v\n%s", err, x)
	}
	if !strings.Contains(x, "# my comment") || !strings.Contains(x, `[projects."/home/x"]`) || strings.Contains(x, "docs.example") {
		t.Fatalf("codex:\n%s", x)
	}
	if !strings.Contains(x, "startup_timeout_sec = 30") || !strings.Contains(x, "[mcp_servers.tool]") {
		t.Fatalf("codex:\n%s", x)
	}

	// Backups of the originals; removed servers left the registry.
	for _, f := range []string{"claude-.claude.json", "codex-config.toml", "qwen-settings.json"} {
		if _, err := os.Stat(filepath.Join(res.Backup, f)); err != nil {
			t.Errorf("backup %s: %v", f, err)
		}
	}
	r2, _, _ := Load(o.Hub)
	if _, ok := r2.Servers["docs"]; ok {
		t.Fatal("removed server still in the registry")
	}
	if st, _ := os.Stat(Path(o.Hub)); st.Mode().Perm() != 0o600 {
		t.Fatalf("registry mode %v", st.Mode())
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestChangedCodexKeepsAgentKeys(t *testing.T) {
	o := setup(t)
	r, _ := Ensure(o)
	fl := r.Servers["flutter"]
	ov := fl.Override["codex"]
	ov.Env = map[string]string{"PATH": "/usr/bin"}
	fl.Override["codex"] = ov
	r.Servers["flutter"] = fl
	_ = Save(o.Hub, r)
	if _, err := Apply(o); err != nil {
		t.Fatal(err)
	}
	x := read(t, o, ".codex/config.toml")
	var doc struct {
		MCP map[string]map[string]any `toml:"mcp_servers"`
	}
	if _, err := toml.Decode(x, &doc); err != nil {
		t.Fatal(err)
	}
	f := doc.MCP["flutter"]
	if f["startup_timeout_sec"] != int64(30) || f["env"].(map[string]any)["PATH"] != "/usr/bin" {
		t.Fatalf("flutter %v\n%s", f, x)
	}
	if strings.Count(x, "[mcp_servers.flutter]") != 1 {
		t.Fatalf("flutter table twice:\n%s", x)
	}
}

func TestInsertIntoConfigWithoutServers(t *testing.T) {
	o := setup(t)
	if err := os.MkdirAll(filepath.Join(o.Home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	gem := "{\n  \"theme\": \"x\"\n}\n"
	_ = os.WriteFile(filepath.Join(o.Home, ".gemini", "settings.json"), []byte(gem), 0o600)
	r, _ := Ensure(o)
	d := r.Servers["docs"]
	d.Agents["gemini"] = true
	r.Servers["docs"] = d
	_ = Save(o.Hub, r)
	if _, err := Apply(o); err != nil {
		t.Fatal(err)
	}
	g := read(t, o, ".gemini/settings.json")
	var m map[string]any
	if err := json.Unmarshal([]byte(g), &m); err != nil {
		t.Fatalf("%v\n%s", err, g)
	}
	if !strings.HasPrefix(g, "{\n  \"theme\": \"x\",\n  \"mcpServers\": {\n    \"docs\": {") {
		t.Fatalf("gemini:\n%s", g)
	}
	if m["mcpServers"].(map[string]any)["docs"].(map[string]any)["httpUrl"] != "https://docs.example/mcp" {
		t.Fatalf("gemini docs %v", m)
	}
}

func TestChangedUnderneathIsNotOverwritten(t *testing.T) {
	o := setup(t)
	tg := Target{ID: "claude", Label: "Claude Code", Path: filepath.Join(o.Home, ".claude.json"), Flavor: "claude"}
	d := Def{Command: "x"}
	// The agent rewrites its config on every read: Covey gives up rather than overwrite it.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.WriteFile(tg.Path, []byte(strings.Replace(claudeJSON, "12", string(rune('1'+i%9))+"2", 1)), 0o600)
		}
	}()
	_, err := applyTarget(tg, map[string]*Def{"new": &d}, filepath.Join(o.Hub, ".rollback", "t"))
	close(stop)
	<-done
	// Either it caught a quiet moment and wrote a valid config, or it refused (it may also
	// have read a half-written file, which it refuses to edit).
	t.Logf("apply under churn: %v", err)
	var m map[string]any
	if json.Unmarshal([]byte(read(t, o, ".claude.json")), &m) != nil {
		t.Fatal("config left invalid")
	}
}

func TestMaskAndUnmask(t *testing.T) {
	d := Def{Command: "x", Env: map[string]string{"API_KEY": "secret", "PATH": "/bin"}}
	m := Masked(Registry{Servers: map[string]Server{"a": {Def: d}}}).Servers["a"]
	if m.Env["API_KEY"] != MaskValue || d.Env["API_KEY"] != "secret" {
		t.Fatalf("mask %v / %v", m.Env, d.Env)
	}
	back := Unmask(Def{Command: "x", Env: map[string]string{"API_KEY": MaskValue, "PATH": "/usr/bin"}}, d)
	if back.Env["API_KEY"] != "secret" || back.Env["PATH"] != "/usr/bin" {
		t.Fatalf("unmask %v", back.Env)
	}
	if got := InlineSecrets(d); len(got) != 1 || got[0] != "API_KEY" {
		t.Fatalf("inline %v", got)
	}
}

func TestTOMLHeader(t *testing.T) {
	for line, want := range map[string]string{
		`[mcp_servers.a-b]`:            "mcp_servers|a-b",
		` [mcp_servers."x.y".env] # c`: "mcp_servers|x.y|env",
		`[projects."/home/x"]`:         "projects|/home/x",
		`[[arr.of]]`:                   "arr|of",
	} {
		p, ok := tomlHeader(line)
		if !ok || strings.Join(p, "|") != want {
			t.Errorf("%s: %v %v", line, p, ok)
		}
	}
	if _, ok := tomlHeader(`a = "[x]"`); ok {
		t.Error("not a header")
	}
}

func TestInlineCredentialStaysInAgentConfig(t *testing.T) {
	o := setup(t)
	cfg := strings.Replace(claudeJSON, `"env": {}`, `"env": {"API_KEY": "s3cret", "MODE": "x"}`, 1)
	_ = os.WriteFile(filepath.Join(o.Home, ".claude.json"), []byte(cfg), 0o600)
	r, _ := Ensure(o)
	raw, _ := os.ReadFile(Path(o.Hub))
	if strings.Contains(string(raw), "s3cret") {
		t.Fatal("the registry copied a credential")
	}
	fl := r.Servers["flutter"]
	if fl.Env["API_KEY"] != KeptValue || fl.Env["MODE"] != "x" {
		t.Fatalf("flutter %+v", fl)
	}
	fl.Args = []string{"mcp-server", "--v2"}
	r.Servers["flutter"] = fl
	_ = Save(o.Hub, r)
	if res, err := Apply(o); err != nil || len(res.Errors) > 0 || len(res.Written) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	c := read(t, o, ".claude.json")
	if !strings.Contains(c, `"API_KEY": "s3cret"`) || !strings.Contains(c, `"--v2"`) {
		t.Fatalf("claude:\n%s", c)
	}
	if p, _ := MakePlan(o); len(p.Changes) != 0 || len(p.Inline["flutter"]) != 1 {
		t.Fatalf("plan %+v", p)
	}
}

// The agy CLI's own config wins over the Antigravity IDE folder.
func TestAgyTargetIsTheCLIConfig(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o700); err != nil {
		t.Fatal(err)
	}
	agy := func() string {
		for _, tg := range Targets(home) {
			if tg.ID == "agy" {
				return tg.Show
			}
		}
		return ""
	}
	if got := agy(); got != "~/.gemini/antigravity/mcp_config.json" {
		t.Fatalf("IDE only: %q", got)
	}
	cfg := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := agy(); got != "~/.gemini/config/mcp_config.json" {
		t.Fatalf("with the CLI config: %q", got)
	}
}

// An agent found after the registry was made (agy here) keeps its own servers, gets those every
// agent has, and loses only what the owner removed. Before adopt, the first apply emptied it.
func TestAgentFoundLaterKeepsItsServers(t *testing.T) {
	o := setup(t)
	r, err := Ensure(o)
	if err != nil {
		t.Fatal(err)
	}
	r.Servers["old"] = Server{Def: Def{Command: "old-mcp"}, Agents: map[string]bool{"claude": true}, Removed: true}
	r.Servers["covey"] = Server{Def: Def{Command: "covey", Args: []string{"mcp"}}, Agents: map[string]bool{"claude": true, "qwen": true, "codex": true}}
	r.Servers["claude-only"] = Server{Def: Def{Command: "c"}, Agents: map[string]bool{"claude": true, "qwen": false, "codex": false}}
	if err := Save(o.Hub, r); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(o.Home, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	agyJSON := `{"mcpServers":{"own":{"command":"own-mcp"},"old":{"command":"old-mcp"},"docs":{"serverUrl":"https://docs.example/mcp"}}}`
	if err := os.WriteFile(cfg, []byte(agyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := MakePlan(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range p.Changes {
		if c.Target == "agy" && c.Op == "remove" && c.Server != "old" {
			t.Fatalf("plan removes %s from agy", c.Server)
		}
	}
	res, err := Apply(o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Errors["agy"] != "" {
		t.Fatal(res.Errors["agy"])
	}
	var got struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(read(t, o, ".gemini/config/mcp_config.json")), &got); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"own", "docs", "covey", "flutter"} {
		if _, ok := got.MCPServers[name]; !ok {
			t.Errorf("agy lacks %s: %v", name, got.MCPServers)
		}
	}
	for _, name := range []string{"old", "claude-only"} {
		if _, ok := got.MCPServers[name]; ok {
			t.Errorf("agy still has %s", name)
		}
	}
	r, _ = Ensure(o)
	if !r.Servers["own"].Agents["agy"] || r.Servers["claude-only"].Agents["agy"] {
		t.Fatalf("registry after adoption: own %+v, claude-only %+v", r.Servers["own"].Agents, r.Servers["claude-only"].Agents)
	}
	// Applying again changes nothing.
	if res, err := Apply(o); err != nil || len(res.Written) != 0 {
		t.Fatalf("second apply: %v %+v", err, res)
	}
}
