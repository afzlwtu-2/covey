// Tests Covey's Codex status line provider: Codex's snapshot becomes Covey's line, the line becomes Codex's UI tree, the MCP exchange Codex performs, and install/uninstall edits of Codex's config.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const codexSnapJSON = `{"account":{"rate_limits":[{"limit_id":"codex","limit_name":null,
 "primary_limit":{"used_percent":72,"window_minutes":300,"resets_at":%d},
 "secondary_limit":{"used_percent":95,"window_minutes":10080,"resets_at":null}}]},
 "thread":{"id":"t1","model":{"display_name":"gpt-6.1-sol","reasoning_level":"high"},
 "workspace":{"cwd":"/nowhere"},"usage":{"context":{"used_percentage":63}}}}`

func fakeCodexStatusline(offline bool) *codexStatusline {
	return &codexStatusline{state: os.TempDir(), account: "osama", api: func(_ context.Context, _, path string, out any) error {
		if offline {
			return errors.New("offline")
		}
		var b string
		switch {
		case strings.HasSuffix(path, "/mode"):
			b = `{"mode":"unattended"}`
		default:
			b = `{"quotas":[{"provider":"codex","account":"osama","limits":[{"window":"month","used_percent":11}]}]}`
		}
		return json.Unmarshal([]byte(b), out)
	}}
}

func TestCodexStatuslineLine(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	var s codexSnapshot
	if err := json.Unmarshal([]byte(strings.Replace(codexSnapJSON, "%d", "1800007200", 1)), &s); err != nil {
		t.Fatal(err)
	}
	line := sgrRE.ReplaceAllString(fakeCodexStatusline(false).line(context.Background(), s, now), "")
	for _, want := range []string{"osama · gpt-6.1-sol · high", "5h 28% left ↻2h", "wk 5% left", "ctx 63%", "unattended"} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q lacks %q", line, want)
		}
	}
	// Without Codex's own readout, Covey's quota for the sign-in fills in; offline says so.
	s.Account.RateLimits = nil
	if line := sgrRE.ReplaceAllString(fakeCodexStatusline(false).line(context.Background(), s, now), ""); !strings.Contains(line, "mo 89% left") {
		t.Errorf("Covey quota fallback: %q", line)
	}
	if line := sgrRE.ReplaceAllString(fakeCodexStatusline(true).line(context.Background(), s, now), ""); !strings.Contains(line, "covey: agent offline") {
		t.Errorf("offline: %q", line)
	}
}

func TestCodexUITreeColours(t *testing.T) {
	tree := codexUITree("osama · 5h " + slRed + "8% left" + slReset + " · " + slDim + "x" + slReset)
	b, _ := json.Marshal(tree)
	want := `{"children":["osama · 5h ",{"children":["8% left"],"props":{"color":"red"},"type":"text"}," · ",{"children":["x"],"props":{"color":"status-metadata"},"type":"text"}],"props":{"maxLines":1},"type":"text"}`
	if string(b) != want {
		t.Fatalf("tree:\n%s\nwant\n%s", b, want)
	}
	if codexUITree(slDim+slReset) != nil {
		t.Fatal("an empty line clears the footer (null tree)")
	}
}

func TestCodexStatuslineMCPExchange(t *testing.T) {
	snap := strings.Replace(codexSnapJSON, "%d", "1800007200", 1)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"` + codexStatuslineURI + `","_meta":{"` + codexStatusMetaKey + `":` + strings.ReplaceAll(snap, "\n", "") + `}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"ui://other"}}`,
	}, "\n")
	var out bytes.Buffer
	if err := codexStatuslineMCP(fakeCodexStatusline(false), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("replies: %q", out.String())
	}
	var tools struct {
		Result struct {
			Tools []struct {
				Name string
				Meta map[string]struct {
					Entrypoints []struct{ Type, ResourceURI string } `json:"entrypoints"`
				} `json:"_meta"`
			}
		}
	}
	_ = json.Unmarshal([]byte(lines[1]), &tools)
	if len(tools.Result.Tools) != 1 || tools.Result.Tools[0].Name != codexStatuslineTool ||
		tools.Result.Tools[0].Meta["openai/ui"].Entrypoints[0].Type != "statusline" {
		t.Fatalf("tools/list: %s", lines[1])
	}
	var read struct {
		Result struct {
			Contents []struct{ URI, MimeType, Text string }
		}
	}
	_ = json.Unmarshal([]byte(lines[2]), &read)
	if len(read.Result.Contents) != 1 || read.Result.Contents[0].MimeType != "application/json" || !strings.Contains(read.Result.Contents[0].Text, "gpt-6.1-sol") {
		t.Fatalf("resources/read: %s", lines[2])
	}
	if !strings.Contains(lines[3], `"error"`) {
		t.Fatalf("unknown resource: %s", lines[3])
	}
}

func TestTomlSetKeyKeepsOtherLines(t *testing.T) {
	in := "model = \"x\"\n[tui]\nstatus_line = [\"a\"] # keep\n\n[tui.model_availability_nux]\n\"m\" = 4\n"
	out := tomlSetKey([]byte(in), "tui", "status_line_provider", codexProviderValue)
	out = tomlSetKey(out, "features", codexStatuslineFeature, "true")
	want := "model = \"x\"\n[tui]\nstatus_line_provider = " + codexProviderValue + "\nstatus_line = [\"a\"] # keep\n\n[tui.model_availability_nux]\n\"m\" = 4\n\n[features]\n" + codexStatuslineFeature + " = true\n"
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	if v := tomlGetKey(out, "tui", "status_line_provider"); v != codexProviderValue {
		t.Fatalf("get: %q", v)
	}
	if back := tomlSetKey(out, "tui", "status_line_provider", ""); strings.Contains(string(back), "status_line_provider") {
		t.Fatalf("remove: %s", back)
	}
}

func TestCodexStatuslineInstallUninstall(t *testing.T) {
	home, state, bin := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "covey"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".codex", "config.toml")
	orig := "model = \"m\"\n[tui]\nstatus_line_provider = { server = \"mine\", tool = \"t\" }\n"
	if err := os.WriteFile(cfg, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := installCodexStatusline(state, home); err != nil || !strings.HasPrefix(res, "installed") {
		t.Fatalf("install: %q %v", res, err)
	}
	b, _ := os.ReadFile(cfg)
	for _, want := range []string{"[mcp_servers." + codexStatuslineServer + "]", `"statusline", "codex-mcp"`, codexStatuslineFeature + " = true", codexProviderValue} {
		if !strings.Contains(string(b), want) {
			t.Errorf("config lacks %q:\n%s", want, b)
		}
	}
	if codexStatuslineInstalled(home) != "covey" {
		t.Fatal("status should say covey")
	}
	if res, _ := installCodexStatusline(state, home); res != "already covey" {
		t.Fatalf("second install: %q", res)
	}
	if res, err := uninstallCodexStatusline(state, home); err != nil || res != "restored the previous one" {
		t.Fatalf("uninstall: %q %v", res, err)
	}
	b, _ = os.ReadFile(cfg)
	if !strings.Contains(string(b), `status_line_provider = { server = "mine", tool = "t" }`) || strings.Contains(string(b), "[mcp_servers."+codexStatuslineServer+"]") {
		t.Fatalf("after uninstall:\n%s", b)
	}
}

func TestCodexSigninFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if a := codexSigninFromEnv(env(map[string]string{"COVEY_CLI_ACCOUNT": "osama"})); a != "osama" {
		t.Fatalf("account env: %q", a)
	}
	if a := codexSigninFromEnv(env(map[string]string{"CODEX_HOME": "/s/agentchat/signins/codex/gem"})); a != "gem" {
		t.Fatalf("sign-in folder: %q", a)
	}
	if a := codexSigninFromEnv(env(map[string]string{"CODEX_HOME": "/home/u/.codex"})); a != "" {
		t.Fatalf("default home: %q", a)
	}
}
