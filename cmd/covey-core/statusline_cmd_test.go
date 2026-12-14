// Tests `covey statusline`: byte-preserving settings edits, install and uninstall that keep the agent's previous status line, the limits text, and how agent CLIs and their YOLO flags are recognised.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/agentchat"
)

func TestJSONPathSetKeepsOtherBytes(t *testing.T) {
	in := []byte("{\n  \"b\": 1,   \"hooks\": {\"x\": [1, 2]},\n  \"a\": \"keep  spacing\"\n}\n")
	out, err := jsonPathSet(in, []string{"statusLine"}, map[string]any{"type": "command"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "{\n  \"b\": 1,   \"hooks\": {\"x\": [1, 2]},\n  \"a\": \"keep  spacing\"") {
		t.Fatalf("other members changed:\n%s", out)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil || v["statusLine"].(map[string]any)["type"] != "command" {
		t.Fatalf("bad result %v:\n%s", err, out)
	}
	// Replace, then remove.
	out2, _ := jsonPathSet(out, []string{"statusLine"}, "x")
	if raw, ok, _ := jsonPathGet(out2, []string{"statusLine"}); !ok || string(raw) != `"x"` {
		t.Fatalf("replace: %s", out2)
	}
	out3, _ := jsonPathSet(out2, []string{"statusLine"}, nil)
	v = nil
	if err := json.Unmarshal(out3, &v); err != nil {
		t.Fatalf("remove left invalid JSON: %v\n%s", err, out3)
	}
	if _, ok := v["statusLine"]; ok || string(out3) != string(in) {
		t.Fatalf("remove did not restore the file:\n%q\n%q", out3, in)
	}
}

func TestJSONPathSetNestedAndEmpty(t *testing.T) {
	for _, in := range []string{"{}", "{\n}\n", `{"ui": {"theme": "dark"}}`, `{"ui": {}}`} {
		out, err := jsonPathSet([]byte(in), []string{"ui", "statusLine"}, map[string]any{"type": "command", "command": "c"})
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		var v struct {
			UI map[string]any `json:"ui"`
		}
		if err := json.Unmarshal(out, &v); err != nil || v.UI["statusLine"] == nil {
			t.Fatalf("%s -> %s (%v)", in, out, err)
		}
		if strings.Contains(in, "dark") && v.UI["theme"] != "dark" {
			t.Fatalf("lost theme: %s", out)
		}
	}
}

func TestStatuslineInstallKeepsPrevious(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	agy := statuslineAgents(home)[2]
	if err := os.MkdirAll(filepath.Dir(agy.File), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := `{"model": "m", "statusLine": {"type": "command", "command": "python3 old.py", "enabled": true, "stack_with_default": false}}`
	if err := os.WriteFile(agy.File, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	if res, err := installStatusline(state, agy, false); err != nil || !strings.Contains(res, "previous") {
		t.Fatal(res, err)
	}
	b, _ := os.ReadFile(agy.File)
	raw, _, _ := jsonPathGet(b, agy.Path)
	if !isCoveyStatusline(raw) || !strings.Contains(string(raw), `"stack_with_default": false`) || !strings.Contains(string(b), `"model": "m"`) {
		t.Fatalf("install wrote %s", b)
	}
	if fi, _ := os.Stat(agy.File); fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode changed to %v", fi.Mode().Perm())
	}
	if res, _ := installStatusline(state, agy, false); res != "already covey" {
		t.Fatalf("second install: %s", res)
	}
	if res, err := uninstallStatusline(state, agy); err != nil || !strings.Contains(res, "restored") {
		t.Fatal(res, err)
	}
	b, _ = os.ReadFile(agy.File)
	if !strings.Contains(string(b), "python3 old.py") {
		t.Fatalf("previous not restored: %s", b)
	}
	// A missing agent is left alone.
	if res, _ := installStatusline(state, statuslineAgents(home)[0], false); !strings.HasPrefix(res, "skipped") {
		t.Fatalf("claude not installed: %s", res)
	}
}

func plainSL(s string) string {
	return strings.NewReplacer(slRed, "", slAmber, "", slGreen, "", slReset, "", slDim, "").Replace(s)
}

func TestLimitsTextShowsWhatIsLeftForTheModel(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	agy := []agentchat.Limit{
		{Window: "week · Gemini", UsedPercent: 98, ResetsAt: now.Add(3 * time.Hour).Unix()},
		{Window: "5h · Gemini", UsedPercent: 51, ResetsAt: now.Add(90 * time.Minute).Unix()},
		{Window: "week · other models", UsedPercent: 10, ResetsAt: now.Add(4*24*time.Hour + 6*time.Hour).Unix()},
		{Window: "5h · other models", UsedPercent: 1},
	}
	for model, want := range map[string]string{
		"Gemini 3.8 Flash (High)": "5h 49% left ↻1h · wk 2% left ↻3h",
		"Claude Sonnet 5.5":       "5h 99% left · wk 90% left ↻4d 6h",
		"":                        "5h 49% left ↻1h · wk 2% left ↻3h", // unknown model: the tightest
	} {
		if got := plainSL(limitsText(agy, model, now)); got != want {
			t.Errorf("%q: got %q, want %q", model, got, want)
		}
	}
	claude := []agentchat.Limit{
		{Window: "5h", UsedPercent: 78, ResetsAt: now.Add(2 * time.Hour).Unix()},
		{Window: "week", UsedPercent: 7},
		{Window: "week · Opus", UsedPercent: 40},
		{Window: "month", UsedPercent: 9, ResetsAt: now.Add(10 * 24 * time.Hour).Unix()},
	}
	if got := plainSL(limitsText(claude, "Sonnet 5.5", now)); got != "5h 22% left ↻2h · wk 93% left · mo 91% left ↻10d" {
		t.Errorf("sonnet: %q", got)
	}
	if got := plainSL(limitsText(claude, "Opus 5.5", now)); !strings.Contains(got, "wk 60% left") {
		t.Errorf("opus uses its own weekly window: %q", got)
	}
}

func TestStatuslineText(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	var in statuslineInput
	_ = json.Unmarshal([]byte(`{"model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"},"effort":{"level":"high"},
		"context_window":{"used_percentage":63}}`), &in)
	s := agentchat.CLISession{AccountLabel: "hsaan", Permissions: agentchat.CLIYOLO}
	st := agentchat.CLIStatus{Mode: "attended", Limits: []agentchat.Limit{{Window: "5h", UsedPercent: 78, ResetsAt: now.Add(2 * time.Hour).Unix()}}}
	got := plainSL(statuslineText(s, st, in, "lock ✓", now))
	if want := "hsaan · Opus 5.5 · high · 5h 22% left ↻2h · ctx 63% · attended · lock ✓"; got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if strings.Contains(got, "YOLO") {
		t.Fatal("the agent shows its own approval mode")
	}
	// Antigravity puts the effort in the model name and in model.effort: shown once.
	_ = json.Unmarshal([]byte(`{"model":{"display_name":"Gemini 3.8 Flash (High)","effort":"high"},"effort":null}`), &in)
	in.Ctx.Used = nil
	if got := plainSL(statuslineText(agentchat.CLISession{}, agentchat.CLIStatus{}, in, "", now)); got != "Gemini 3.8 Flash (High)" {
		t.Fatalf("agy: %q", got)
	}
}

func TestCLIAgentOfArgv(t *testing.T) {
	for argv, want := range map[string]string{
		"/home/u/.local/bin/claude":                             "claude",
		"/home/u/.local/bin/claude --resume x":                  "claude",
		"/opt/node /home/u/.local/lib/qwen-code/lib/cli.js":     "qwen",
		"node /usr/lib/node_modules/@openai/codex/bin/codex.js": "codex",
		"/home/u/.local/bin/agy --dangerously-skip-permissions": "agy",
		"/usr/bin/fish":                     "",
		"/usr/bin/tmux new":                 "",
		"python3 /home/u/.local/bin/ch run": "",
	} {
		if got := cliAgentOfArgv(strings.Fields(argv)); got != want {
			t.Errorf("%s: got %q want %q", argv, got, want)
		}
	}
}

func TestCLIPermissionsAndPrintMode(t *testing.T) {
	yolo := map[string][]string{
		"claude": {"claude", "--dangerously-skip-permissions"},
		"codex":  {"codex", "resume", "x", "--dangerously-bypass-approvals-and-sandbox"},
		"qwen":   {"qwen", "--approval-mode", "yolo"},
		"agy":    {"agy", "--dangerously-skip-permissions"},
	}
	for agent, argv := range yolo {
		if got := cliPermissions(cliProc{Provider: agent, Argv: argv}); got != agentchat.CLIYOLO {
			t.Errorf("%s: %q", agent, got)
		}
	}
	if got := cliPermissions(cliProc{Provider: "claude", Argv: []string{"claude"}}); got != "" {
		t.Errorf("plain claude: %q", got)
	}
	if got := cliPermissions(cliProc{Provider: "claude", Argv: []string{"claude"}, environ: "A=1\x00" + agentchat.EnvCLIPermissions + "=yolo"}); got != "yolo" {
		t.Errorf("env: %q", got)
	}
	if !cliPrintMode([]string{"claude", "-p", "--output-format", "stream-json"}) || !cliPrintMode([]string{"codex", "exec", "hi"}) || cliPrintMode([]string{"claude", "--resume", "x"}) {
		t.Error("print mode detection")
	}
}
