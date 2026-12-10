package tmuxtabs

import (
	"strings"
	"testing"
)

var r40 = strings.Repeat("─", 40)

// Bottom-of-screen samples captured from claude, codex, qwen and agy (same as the laptop script's tests).
var screens = []struct {
	name, want string
	tail       []string
}{
	{"claude working, user typing a draft", "run", []string{"● text", "* Determining… (1m 59s · ↓ 2.7k tokens)", r40, "❯ my draft text", r40, "  ~/x · Opus", "  weekly", "  ›› bypass permissions on (shift+tab to cycle)"}},
	{"claude working", "run", []string{"✶ Harmonizing… (6m 8s · ↓ 20.4k tokens)", "  ⎿  Tip: Esc twice to rewind", r40, "❯ ", r40, "  ~/x", "  weekly", "  ⏵⏵ bypass permissions on · esc to interrupt"}},
	{"claude idle", "idle", []string{"● Done. All good.", "✻ Worked for 2m 3s", r40, "❯ ", r40, "  ~/x · Opus", "  weekly", "  ⏵⏵ bypass permissions on (shift+tab to cycle)"}},
	{"claude permission prompt", "wait", []string{"│ rm -rf x", " Do you want to proceed?", " ❯ 1. Yes", "   2. No", " Tab to amend · ctrl+x r to report unwanted prompt · Esc to cancel"}},
	{"claude API error", "err", []string{"● Working", "  ⎿  API Error: 529 overloaded", r40, "❯ ", r40, "  ~/x", "  weekly", "  ⏵⏵ bypass"}},
	{"claude reply quoting dialog hints", "idle", []string{"● Press Esc to cancel the dialog, Enter to select.", r40, "❯ ", r40, "  ~/x", "  weekly", "  ⏵⏵ bypass"}},
	{"codex working", "run", []string{"• Working (5s • esc to interrupt)", "› Ask Codex to do anything", "  gpt · Full Access", "  ? for shortcuts"}},
	{"codex error", "err", []string{"■ The 'gpt' model is not supported.", "› Ask Codex to do anything", "  gpt", "  ← for agents · ? for shortcuts"}},
	{"codex approval", "wait", []string{"Would you like to run the following command?", "$ rm x", "› 1. Yes, proceed (y)", "  2. No (esc)", "Press enter to confirm or esc to cancel"}},
	{"qwen working", "run", []string{"  > prompt", "  .. Summoning the cloud of wisdom... (9s · esc to cancel)", r40, "*   Type your message or @path/to/file", r40, "  qwen3.8-max", "  quota", "  Enter to steer · Ctrl+Q to queue · YOLO mode"}},
	{"qwen error", "err", []string{"  ✕ Quota exhausted: Your token-plan 1-month quota has been exhausted.", "    Please retry", "    at 12-20 16:00:00 UTC.)", r40, "*   Type your message or @path/to/file", r40, "  qwen", "  quota", "  YOLO mode (shift + tab to cycle)"}},
	{"agy working", "run", []string{"● Running (sleep 20)", "⣷  Running command... 4s", "└ Tip: x", r40, ">", r40, "esc to cancel        accept-edits", "Full access"}},
	{"agy idle", "idle", []string{"● Ran (x)", "  ok", r40, ">", r40, "? for shortcuts      accept-edits", "Full access"}},
	{"agy trust prompt", "wait", []string{"Do you trust the contents of this project?", "> Yes, I trust this folder", "  No, exit", "  ↑/↓ Navigate · enter Confirm", "accept-edits · Gemini", "Full access"}},
}

func TestClassify(t *testing.T) {
	for _, s := range screens {
		if got, _ := Classify(s.tail, ""); got != s.want {
			t.Errorf("%s: got %s, want %s", s.name, got, s.want)
		}
	}
	idle := screens[2].tail
	for hook, want := range map[string]string{"run": "done", "wait": "wait", "err": "err"} {
		if got, _ := Classify(idle, hook); got != want {
			t.Errorf("claude idle + hook %s: got %s, want %s", hook, got, want)
		}
	}
}

func TestAgentState(t *testing.T) {
	cases := []struct {
		state    string
		dialogUp bool
		previous string
		seen     bool
		want     string
	}{
		{"done", false, "run", false, "done"},
		{"done", false, "run", true, "fin"}, // finished and looked at: the green check stays
		{"idle", false, "fin", false, "fin"},
		{"idle", false, "done", true, "fin"},
		{"run", false, "fin", true, "run"},
		{"err", false, "run", true, "erred"},
		{"idle", false, "erred", false, "erred"},
		{"wait", false, "fin", true, "fin"}, // idle-notification hook while viewed
		{"wait", true, "fin", true, "wait"}, // a real dialog always shows
		{"idle", false, "", true, "idle"},
	}
	for _, c := range cases {
		if got := AgentState(c.state, c.dialogUp, c.previous, c.seen); got != c.want {
			t.Errorf("AgentState(%+v) = %s, want %s", c, got, c.want)
		}
	}
}

func TestPlainStateAndIcons(t *testing.T) {
	plain := []struct {
		command, previous string
		seen              bool
		want              string
	}{
		{"fish", "", false, "shell"},
		{"htop", "shell", true, "cmd"},
		{"fish", "cmd", false, "cmddone"},
		{"fish", "cmd", true, "shell"},
		{"bash", "cmddone", false, "cmddone"},
		{"fish", "run", false, "shell"}, // an agent exited: not a finished command
	}
	for _, c := range plain {
		if got := PlainState(c.command, c.previous, c.seen); got != c.want {
			t.Errorf("PlainState(%+v) = %s, want %s", c, got, c.want)
		}
	}
	for command, want := range map[string]string{"nvim": "\U000f06ff", "python3.12": "\U000f0c19",
		"Node": "\U000f0c13", "ssh": "\U000f0fe1", "zellij": "\U000f0c37", "pkg": "\U000f1464", "7z": CmdIcon} {
		if got := CommandIcon(command); got != want {
			t.Errorf("CommandIcon(%s) = %q, want %q", command, got, want)
		}
	}
}

func TestCompact(t *testing.T) {
	for text, want := range map[string]string{
		"Phone wake over LAN with idle timeout": "Phone wake…",
		"Short topic":                           "Short topic",
		"Appwrite staging migration":            "Appwrite…",
	} {
		if got := Compact(text, LabelWidth); got != want {
			t.Errorf("Compact(%q) = %q, want %q", text, got, want)
		}
	}
	if got := Compact("Phone wake over LAN with idle timeout", 18); got != "Phone wake over…" {
		t.Errorf("Compact 18 = %q (laptop width)", got)
	}
}
