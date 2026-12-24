// Tests the terminal chat screen's model: Markdown and the timeline fit 40 and 120 columns with paths keeping their last folder, events and deltas apply as the app applies them, scrolling holds still above the bottom, the composer edits multi-line text and completes slash commands, the dock answers permissions and questions, and keys and taps act as the help line says.
package main

import (
	"bufio"
	"fmt"
	"strings"
	"testing"
	"time"

	"covey/internal/agentchat"
)

const chatTestHome = "/home/owner"

func plainLines(ss [][]seg) []string {
	var out []string
	for _, l := range ss {
		var b strings.Builder
		for _, s := range l {
			b.WriteString(s.text)
		}
		out = append(out, b.String())
	}
	return out
}

func TestChatMarkdown(t *testing.T) {
	md := "# Release notes\n\nSome **bold** and *italic* text with `code` and a [link](https://example.com/very/long/path).\n\n" +
		"- first item that is long enough to wrap around the narrow phone screen\n  - nested item\n1. numbered\n- [x] done task\n\n" +
		"> a quote\n\n---\n\n```go\nfunc main() { fmt.Println(\"a very long line of code that must be cut where it ends\") }\n```\n| a | b |\n|---|---|\n| 1 | 2 |"
	for _, w := range []int{39, 119} {
		lines := markdownLines(md, w, "")
		text := strings.Join(plainLines(lines), "\n")
		for _, l := range plainLines(lines) {
			if textWidth(l) > w {
				t.Errorf("width %d: line of %d cells: %q", w, textWidth(l), l)
			}
		}
		for _, want := range []string{"Release notes", "bold", "italic", "code", "link", "• first item", "  • nested item", "1. numbered", "☑ done task", "│ a quote", "─", "│ func main()", "1 │ 2"} {
			if !strings.Contains(text, want) {
				t.Errorf("width %d: no %q in\n%s", w, want, text)
			}
		}
		for _, gone := range []string{"**", "```", "# ", "|---"} {
			if strings.Contains(text, gone) {
				t.Errorf("width %d: markup %q left in\n%s", w, gone, text)
			}
		}
	}
	// Styles: bold, italic and code carry their SGR codes; a wrapped bullet hangs.
	segs := markdownLines("**b** *i* `c`", 40, "")[0]
	styles := map[string]string{}
	for _, s := range segs {
		styles[strings.TrimSpace(s.text)] = s.style
	}
	if styles["b"] != "1" || styles["i"] != "3" || styles["c"] != "36" {
		t.Errorf("styles %v", styles)
	}
	wrapped := plainLines(markdownLines("- "+strings.Repeat("word ", 20), 30, ""))
	if len(wrapped) < 3 || !strings.HasPrefix(wrapped[1], "  ") || strings.HasPrefix(wrapped[1], "  •") {
		t.Errorf("a bullet's lines should hang under its text: %q", wrapped)
	}
	// snake_case and 2*3*4 stay as written.
	if got := strings.Join(plainLines(markdownLines("use snake_case_names and 2*3*4", 60, "")), ""); got != "use snake_case_names and 2*3*4" {
		t.Errorf("plain text changed: %q", got)
	}
}

// chatFixture is a chat with every kind of item, a long title and a deep folder.
func chatFixture(w, h int) *chatView {
	v := newChatView(true, chatTestHome, "")
	v.width, v.height = w, h
	v.now = func() time.Time { return time.UnixMilli(1_700_000_100_000) }
	long := chatTestHome + "/@Projects/clients/a-really-long-client-workspace-name/deeply/nested/internal/agentchat/session.go"
	items := []agentchat.Item{
		{ID: "u1", Kind: agentchat.KindUser, Text: "Fix the pairing bug where the phone shows the wrong fingerprint after a restart\nand add a test"},
		{ID: "th1", Kind: agentchat.KindThought, Text: "The fingerprint is cached in the invitation.\nLet me read the pairing code."},
		{ID: "t1", Kind: agentchat.KindTool, Tool: &agentchat.Tool{Name: "Read", Kind: "read", Status: "done", Input: long, Output: "package agentchat\n" + strings.Repeat("x", 300)}},
		{ID: "t2", Kind: agentchat.KindTool, Tool: &agentchat.Tool{Name: "Bash", Title: "Run a command", Kind: "exec", Status: "failed", Input: "go test ./internal/agentchat/ -run TestPairingFingerprintAfterRestart -count=1", Output: "FAIL"}},
		{ID: "t3", Kind: agentchat.KindTool, Tool: &agentchat.Tool{Name: "Edit", Status: "running", Input: long, Diffs: []agentchat.Diff{{Path: long, Patch: "@@ -1 +1 @@\n-old line\n+new line", Added: 1, Gone: 1}}}},
		{ID: "p1", Kind: agentchat.KindPlan, Plan: []agentchat.PlanStep{{Text: "Read the code", Status: "completed"}, {Text: "Fix the cache", Status: "in_progress"}, {Text: "Write a test that restarts the phone", Status: "pending"}}},
		{ID: "x1", Kind: agentchat.KindText, Text: "## Done\n\nThe fingerprint now comes from the **live** key. See `pairing.go`.\n\n- one\n- two"},
		{ID: "r1", Kind: agentchat.KindRequest, Request: &agentchat.Request{Kind: agentchat.RequestQuestion, Title: "Which branch?", State: "answered", Answer: "main"}},
		{ID: "n1", Kind: agentchat.KindNotice, Text: "Context compacted"},
		{ID: "e1", Kind: agentchat.KindError, Text: "The agent stopped: usage limit reached"},
	}
	for i := 0; i < 40; i++ {
		items = append(items, agentchat.Item{ID: fmt.Sprintf("m%02d", i), Kind: agentchat.KindText, Text: fmt.Sprintf("Reply %02d with enough words to wrap on a phone's narrow terminal screen", i)})
	}
	v.apply(agentchat.Events{Seq: 10, Reset: true, Items: items, Info: &agentchat.Info{
		ID: "c1", Provider: "claude", Title: "Fix the pairing bug where the phone shows the wrong fingerprint", Cwd: chatTestHome + "/@Projects/mine/covey",
		Status: agentchat.StatusIdle, Model: "opus", ResolvedModel: "claude-opus-4-5-20251101", Effort: "high", Mode: "bypassPermissions",
		Models:   []agentchat.Option{{ID: "opus", Name: "Opus", Efforts: []string{"low", "medium", "high"}}, {ID: "sonnet", Name: "Sonnet"}},
		Modes:    []agentchat.Option{{ID: "default", Name: "Default"}, {ID: "bypassPermissions", Name: "Bypass permissions (YOLO)"}},
		Usage:    &agentchat.Usage{ContextUsed: 84_000, ContextSize: 200_000},
		Commands: []agentchat.Command{{Name: "compact", Description: "Compact the context"}, {Name: "context", Description: "Show the context"}, {Name: "review"}},
	}})
	v.deviceMode = agentchat.ModeAttended
	return v
}

func checkChatFits(t *testing.T, v *chatView, lines []string) {
	t.Helper()
	if len(lines) > v.height {
		t.Errorf("%d lines on a %d-line screen", len(lines), v.height)
	}
	for _, s := range lines {
		if n := textWidth(stripANSI(s)); n > v.width {
			t.Errorf("line of %d cells at width %d: %q", n, v.width, stripANSI(s))
		}
	}
}

func TestChatScreenFitsEveryWidth(t *testing.T) {
	for _, size := range [][2]int{{40, 30}, {40, 12}, {60, 20}, {120, 40}} {
		v := chatFixture(size[0], size[1])
		v.verbose = true // every step and thought in full
		lines, cur := v.render()
		checkChatFits(t, v, lines)
		if cur == nil || cur[1] > len(lines) || cur[0] > v.width {
			t.Errorf("%v: cursor %v outside the screen", size, cur)
		}
		// Scroll through the whole chat: every page fits.
		for i := 0; i < 60; i++ {
			v.key(tkey{name: "pgup"})
			lines, _ = v.render()
			checkChatFits(t, v, lines)
		}
		text := screenText(lines)
		if !strings.Contains(text, "Fix the pairing") {
			t.Errorf("%v: the top of the chat is not reachable:\n%s", size, text)
		}
		// Collapsed again, a step's path keeps its last name.
		v.verbose = false
		v.key(tkey{name: "end"})
		for i := 0; i < 60 && !strings.Contains(text, "session.go"); i++ {
			v.key(tkey{name: "pgup"})
			lines, _ = v.render()
			text = screenText(lines)
		}
		if !strings.Contains(text, "session.go") {
			t.Errorf("%v: a step's path lost its last name:\n%s", size, text)
		}
	}
	// At 40 columns the settings line keeps YOLO and the context use.
	v := chatFixture(40, 30)
	lines, _ := v.render()
	text := screenText(lines)
	for _, want := range []string{"YOLO", "ctx 42%", "attended", "◆ Fix the pairing", "↵ send"} {
		if !strings.Contains(text, want) {
			t.Errorf("40 columns: no %q in\n%s", want, text)
		}
	}
	v = chatFixture(120, 40)
	lines, _ = v.render()
	text = screenText(lines)
	for _, want := range []string{"claude-opus-4-5-20251101", "high", "Claude · covey", "^o details"} {
		if !strings.Contains(text, want) {
			t.Errorf("120 columns: no %q in\n%s", want, text)
		}
	}
}

func TestChatApplyEvents(t *testing.T) {
	v := chatFixture(40, 30)
	n := len(v.items)
	cmds := v.info.Commands
	// A new streaming reply, then its text in deltas.
	if !v.apply(agentchat.Events{Seq: 11, Items: []agentchat.Item{{ID: "s1", Kind: agentchat.KindText, Text: "Work", Streaming: true}}, Info: &agentchat.Info{ID: "c1", Status: agentchat.StatusWorking, Provider: "claude"}}) {
		t.Fatal("in step")
	}
	if len(v.items) != n+1 || len(v.info.Commands) != len(cmds) {
		t.Fatalf("items %d (want %d), commands %v (kept when not sent)", len(v.items), n+1, v.info.Commands)
	}
	v.apply(agentchat.Events{Seq: 12, Deltas: []agentchat.Delta{{ID: "s1", Text: "ing on it"}}})
	if it := v.items[v.find("s1")]; it.Text != "Working on it" || !it.Streaming || v.seq != 12 {
		t.Fatalf("delta: %+v seq %d", it, v.seq)
	}
	// An updated item replaces its old copy in place.
	v.apply(agentchat.Events{Seq: 13, Items: []agentchat.Item{{ID: "t3", Kind: agentchat.KindTool, Tool: &agentchat.Tool{Name: "Edit", Status: "done"}}}})
	if v.items[v.find("t3")].Tool.Status != "done" || v.find("t3") != 4 {
		t.Fatalf("t3 moved or did not change: %d", v.find("t3"))
	}
	// A queued message moves to where the agent read it.
	v.apply(agentchat.Events{Seq: 14, Items: []agentchat.Item{{ID: "q1", Kind: agentchat.KindUser, Text: "also this", Queued: true}, {ID: "s2", Kind: agentchat.KindText, Text: "more"}}})
	if len(v.queued()) != 1 {
		t.Fatal("no queued message")
	}
	lines, _ := v.render()
	if !strings.Contains(screenText(lines), "queued · also this") {
		t.Errorf("the queued message is not above the box:\n%s", screenText(lines))
	}
	v.apply(agentchat.Events{Seq: 15, Items: []agentchat.Item{{ID: "q1", Kind: agentchat.KindUser, Text: "also this"}}})
	if v.items[len(v.items)-1].ID != "q1" || len(v.queued()) != 0 {
		t.Fatalf("the read message did not move to the end")
	}
	// A delta for an unknown item puts the client out of step: read everything again.
	if v.apply(agentchat.Events{Seq: 16, Deltas: []agentchat.Delta{{ID: "nope", Text: "x"}}}) || v.seq != 0 {
		t.Fatalf("out of step not noticed (seq %d)", v.seq)
	}
	// A reset replaces everything, commands included.
	v.apply(agentchat.Events{Seq: 20, Reset: true, More: true, Items: []agentchat.Item{{ID: "z", Kind: agentchat.KindText, Text: "z"}}, Info: &agentchat.Info{ID: "c1"}})
	if len(v.items) != 1 || !v.more || v.info.Commands != nil {
		t.Fatalf("reset: %d items, more %v, commands %v", len(v.items), v.more, v.info.Commands)
	}
	// An earlier page goes in front, without repeats.
	v.prepend([]agentchat.Item{{ID: "y", Kind: agentchat.KindText}, {ID: "z", Kind: agentchat.KindText}}, false)
	if len(v.items) != 2 || v.items[0].ID != "y" || v.more {
		t.Fatalf("prepend: %+v", v.items)
	}
}

func TestChatScrollHoldsStill(t *testing.T) {
	v := chatFixture(40, 20)
	v.render()
	if !v.follow {
		t.Fatal("a chat opens at its end")
	}
	v.key(tkey{name: "pgup"})
	v.key(tkey{name: "wheelup"})
	lines, _ := v.render()
	top := v.tl[v.top]
	if v.follow {
		t.Fatal("still following after scrolling up")
	}
	// New output below and an earlier page above: the same line stays on top.
	v.apply(agentchat.Events{Seq: 11, Items: []agentchat.Item{{ID: "new1", Kind: agentchat.KindText, Text: strings.Repeat("new words ", 30)}}})
	v.prepend([]agentchat.Item{{ID: "old1", Kind: agentchat.KindText, Text: strings.Repeat("old words ", 30)}}, true)
	lines2, _ := v.render()
	if got := v.tl[v.top]; got.item != top.item || got.off != top.off || screenText(lines) != screenText(lines2) && !strings.Contains(screenText(lines2), stripANSI(lines[v.tlY])) {
		t.Fatalf("the view moved: top was %+v, now %+v", top, got)
	}
	if !strings.Contains(screenText(lines2), "end ↓") {
		t.Errorf("no way back down shown:\n%s", screenText(lines2))
	}
	// End follows again, and new output shows.
	v.key(tkey{name: "end"})
	v.apply(agentchat.Events{Seq: 12, Items: []agentchat.Item{{ID: "new2", Kind: agentchat.KindText, Text: "the newest line"}}})
	lines, _ = v.render()
	if !v.follow || !strings.Contains(screenText(lines), "the newest line") {
		t.Fatalf("not following at the end:\n%s", screenText(lines))
	}
	// Near the first loaded line, the screen asks for the page before it.
	v.more = true
	v.key(tkey{name: "home"})
	v.render()
	if !v.needOlder() {
		t.Error("no earlier page asked for at the top")
	}
	v.loadingOlder, v.slowOlder = true, true
	lines, _ = v.render()
	if !strings.Contains(screenText(lines), "Loading earlier messages") {
		t.Errorf("no loading line after 300 ms:\n%s", screenText(lines))
	}
}

func TestChatComposer(t *testing.T) {
	v := chatFixture(40, 30)
	typeText := func(s string) {
		for _, r := range s {
			v.key(tkey{name: "rune", r: r})
		}
	}
	typeText("first line")
	v.key(tkey{name: "alt-enter"})
	typeText("second")
	v.key(tkey{name: "newline"})
	typeText(strings.Repeat("long ", 12))
	if got := v.comp.text(); got != "first line\nsecond\n"+strings.Repeat("long ", 12) {
		t.Fatalf("text %q", got)
	}
	lines, cur := v.render()
	checkChatFits(t, v, lines)
	if !strings.Contains(screenText(lines), "› first line") || cur == nil {
		t.Fatalf("box not drawn:\n%s", screenText(lines))
	}
	// Up moves within the box (not the timeline), keeping the column.
	v.key(tkey{name: "up"})
	v.key(tkey{name: "up"})
	if v.sel != "" {
		t.Fatal("Up in a multi-line box selected a step")
	}
	v.key(tkey{name: "ctrl-a"})
	v.key(tkey{name: "ctrl-k"})
	v.key(tkey{name: "ctrl-w"})
	if strings.Contains(v.comp.text(), "second") {
		t.Errorf("line kill: %q", v.comp.text())
	}
	v.key(tkey{name: "paste", text: "pasted\r\nlines"})
	if !strings.Contains(v.comp.text(), "pasted\nlines") {
		t.Errorf("paste: %q", v.comp.text())
	}
	v.key(tkey{name: "end"})
	v.key(tkey{name: "ctrl-u"})
	if strings.Contains(v.comp.text(), "lines") {
		t.Errorf("ctrl-u: %q", v.comp.text())
	}
	v.comp.set("")
	// Slash commands: the matches show, Tab completes, Enter sends a whole one.
	typeText("/co")
	lines, _ = v.render()
	text := screenText(lines)
	if !strings.Contains(text, "/compact") || !strings.Contains(text, "/context") || strings.Contains(text, "/review") {
		t.Fatalf("completions:\n%s", text)
	}
	v.key(tkey{name: "down"})
	v.key(tkey{name: "tab"})
	if v.comp.text() != "/context " {
		t.Fatalf("tab completed %q", v.comp.text())
	}
	cmd := v.key(tkey{name: "enter"})
	if cmd.op != "send" || cmd.text != "/context" || v.comp.text() != "" {
		t.Fatalf("enter: %+v, box %q", cmd, v.comp.text())
	}
	// Esc closes the completions; /permissions opens the mode menu here.
	typeText("/perm")
	v.key(tkey{name: "enter"})
	if v.comp.text() != "/permissions " {
		t.Fatalf("enter completed %q", v.comp.text())
	}
	if cmd := v.key(tkey{name: "enter"}); cmd.op != "" || v.menu == nil || v.menu.title != "Permissions" {
		t.Fatalf("/permissions: %+v menu %v", cmd, v.menu)
	}
	cmd = v.key(tkey{name: "enter"}) // the current mode: nothing changes
	if cmd.op != "" || v.menu != nil {
		t.Fatalf("same mode: %+v", cmd)
	}
}

func TestChatDock(t *testing.T) {
	v := chatFixture(40, 30)
	v.apply(agentchat.Events{Seq: 11, Info: &agentchat.Info{ID: "c1", Provider: "claude", Status: agentchat.StatusWaiting}, Items: []agentchat.Item{{ID: "rq", Kind: agentchat.KindRequest, Request: &agentchat.Request{
		Kind: agentchat.RequestPermission, Title: "Run a command", Detail: "rm -rf " + strings.Repeat("/very/long/path", 10), State: "open",
		Choices: []agentchat.Choice{{ID: "allow", Label: "Allow", Kind: "allow"}, {ID: "always", Label: "Always allow", Kind: "allow_always"}, {ID: "deny", Label: "Deny", Kind: "deny"}},
	}}}})
	lines, _ := v.render()
	checkChatFits(t, v, lines)
	text := screenText(lines)
	for _, want := range []string{"⚠ Run a command", " 1 Allow", " 2 Always allow", " 3 Deny", "1-9 answer"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if cmd := v.key(tkey{name: "rune", r: '9'}); cmd.op != "" {
		t.Fatalf("9 answered: %+v", cmd)
	}
	if cmd := v.key(tkey{name: "rune", r: '3'}); cmd.op != "answer" || cmd.answer.Request != "rq" || cmd.answer.Choice != "deny" {
		t.Fatalf("3: %+v", cmd)
	}
	// A tap on a choice answers it.
	for y, n := range v.dockY {
		if n == 1 {
			if cmd := v.key(tkey{name: "click", x: 3, y: y}); cmd.answer.Choice != "allow" {
				t.Fatalf("tap: %+v", cmd)
			}
		}
	}
	// Numbers type into a box that has text.
	v.key(tkey{name: "rune", r: 'x'})
	if cmd := v.key(tkey{name: "rune", r: '1'}); cmd.op != "" || v.comp.text() != "x1" {
		t.Fatalf("typed: %+v %q", cmd, v.comp.text())
	}
	v.comp.set("")

	// One single-choice question answers on the first number.
	ask := func(id string, qs ...agentchat.Question) {
		v.apply(agentchat.Events{Seq: v.seq + 1, Items: []agentchat.Item{
			{ID: "rq", Kind: agentchat.KindRequest, Request: &agentchat.Request{Kind: agentchat.RequestPermission, State: "answered"}},
			{ID: id, Kind: agentchat.KindRequest, Request: &agentchat.Request{Kind: agentchat.RequestQuestion, Title: "Questions", State: "open", Questions: qs}}}})
		v.render()
	}
	ask("q1", agentchat.Question{ID: "a", Question: "Which branch?", Options: []agentchat.QOption{{Label: "main"}, {Label: "dev", Description: "the next release"}}, Other: true})
	if cmd := v.key(tkey{name: "rune", r: '2'}); cmd.answer.Request != "q1" || fmt.Sprint(cmd.answer.Answers) != "map[a:[dev]]" {
		t.Fatalf("quick: %+v", cmd)
	}
	// Or a typed answer.
	for _, r := range "release-1" {
		v.key(tkey{name: "rune", r: r})
	}
	if cmd := v.key(tkey{name: "enter"}); fmt.Sprint(cmd.answer.Answers) != "map[a:[release-1]]" {
		t.Fatalf("typed answer: %+v", cmd)
	}
	// Two questions, one with several answers: numbers pick, Enter moves on and sends.
	ask("q2", agentchat.Question{ID: "a", Question: "Which files?", Multi: true, Options: []agentchat.QOption{{Label: "x.go"}, {Label: "y.go"}, {Label: "z.go"}}},
		agentchat.Question{ID: "b", Question: "Test?", Options: []agentchat.QOption{{Label: "yes"}, {Label: "no"}}})
	for _, r := range "1312" {
		v.key(tkey{name: "rune", r: r})
	}
	lines, _ = v.render()
	if !strings.Contains(screenText(lines), "[x] y.go") || !strings.Contains(screenText(lines), "1 of 2") {
		t.Fatalf("multi picks:\n%s", screenText(lines))
	}
	if cmd := v.key(tkey{name: "enter"}); cmd.op != "" || v.dockQ != 1 {
		t.Fatalf("enter on the first question: %+v", cmd)
	}
	cmd := v.key(tkey{name: "rune", r: '1'})
	if cmd.op != "answer" || fmt.Sprint(cmd.answer.Answers) != "map[a:[z.go y.go] b:[yes]]" {
		t.Fatalf("two questions: %+v", cmd)
	}
	// 0 dismisses.
	if cmd := v.key(tkey{name: "rune", r: '0'}); cmd.op != "answer" || cmd.answer.Answers != nil || cmd.answer.Choice != "" {
		t.Fatalf("dismiss: %+v", cmd)
	}
}

func TestChatKeys(t *testing.T) {
	v := chatFixture(40, 30)
	v.render()
	// Idle: Esc goes back; Ctrl+C twice goes back; Ctrl+D on an empty box goes back.
	if cmd := v.key(tkey{name: "esc"}); cmd.op != "back" {
		t.Fatalf("esc idle: %+v", cmd)
	}
	if cmd := v.key(tkey{name: "ctrl-c"}); cmd.op != "" || !strings.Contains(v.msg, "Ctrl+C again") {
		t.Fatalf("first ctrl-c: %+v %q", cmd, v.msg)
	}
	if cmd := v.key(tkey{name: "ctrl-c"}); cmd.op != "back" {
		t.Fatalf("second ctrl-c: %+v", cmd)
	}
	if cmd := v.key(tkey{name: "ctrl-d"}); cmd.op != "back" {
		t.Fatalf("ctrl-d: %+v", cmd)
	}
	// Working: Esc and Ctrl+C stop the turn; Enter queues.
	v.info.Status = agentchat.StatusWorking
	v.info.TurnStarted = v.now().Add(-75 * time.Second).UnixMilli()
	v.info.TurnTokens = 4200
	lines, _ := v.render()
	text := screenText(lines)
	if !strings.Contains(text, "(1m 15s · ↓ 4.2k tokens)") || !strings.Contains(text, "esc stop") || !strings.Contains(text, "Queue a message") {
		t.Fatalf("working line:\n%s", text)
	}
	for _, k := range []string{"esc", "ctrl-c"} {
		if cmd := v.key(tkey{name: k}); cmd.op != "cancel" {
			t.Fatalf("%s working: %+v", k, cmd)
		}
	}
	v.key(tkey{name: "rune", r: 'q'})
	if cmd := v.key(tkey{name: "enter"}); cmd.op != "send" || cmd.text != "q" {
		t.Fatalf("queue: %+v", cmd)
	}
	v.info.Status = agentchat.StatusIdle
	// Up on an empty box selects the newest step; Enter expands it; Esc lets go.
	v.render()
	v.key(tkey{name: "up"})
	if v.sel == "" {
		t.Fatal("nothing selected")
	}
	first := v.sel
	for i := 0; i < 50 && v.sel != "t2"; i++ {
		v.key(tkey{name: "up"})
	}
	if v.sel != "t2" {
		t.Fatalf("selection never reached the failed step (from %s)", first)
	}
	v.key(tkey{name: "enter"})
	lines, _ = v.render()
	if !v.isExpanded("t2") || !strings.Contains(screenText(lines), "$ go test") || !strings.Contains(screenText(lines), "FAIL") {
		t.Fatalf("expanded step:\n%s", screenText(lines))
	}
	v.key(tkey{name: "esc"})
	if v.sel != "" {
		t.Fatal("esc kept the selection")
	}
	// Tab's menu: model, then effort, sends one change.
	v.key(tkey{name: "tab"})
	if v.menu == nil || v.menu.items[0].op != "models" {
		t.Fatalf("menu %+v", v.menu)
	}
	v.key(tkey{name: "enter"})
	v.key(tkey{name: "home"})
	v.key(tkey{name: "enter"}) // Opus has efforts: choose one
	v.key(tkey{name: "home"})
	cmd := v.key(tkey{name: "enter"})
	if cmd.op != "config" || cmd.config.Effort == nil || *cmd.config.Effort != "low" || cmd.config.Model != nil || v.menu != nil {
		t.Fatalf("effort change: %+v", cmd)
	}
	// Questions and permissions in one step each.
	v.key(tkey{name: "tab"})
	for i, it := range v.menu.items {
		if it.op == "interactions" {
			v.menu.sel = i
		}
	}
	v.key(tkey{name: "enter"})
	v.key(tkey{name: "end"})
	if cmd := v.key(tkey{name: "enter"}); cmd.config.Interaction == nil || *cmd.config.Interaction != agentchat.ModeUnattended {
		t.Fatalf("interaction: %+v", cmd)
	}
	// A tap on YOLO in the settings line opens the permissions.
	lines, _ = v.render()
	for _, s := range v.spans {
		if s.key == "op:modes" {
			v.key(tkey{name: "click", x: s.from, y: s.y})
		}
	}
	if v.menu == nil || v.menu.title != "Permissions" {
		t.Fatalf("tap on YOLO: %v", v.menu)
	}
	v.key(tkey{name: "home"})
	if cmd := v.key(tkey{name: "enter"}); cmd.config.Mode == nil || *cmd.config.Mode != "default" {
		t.Fatalf("mode: %+v", cmd)
	}
	// Rename edits the title in the box.
	v.key(tkey{name: "tab"})
	for i, it := range v.menu.items {
		if it.op == "rename" {
			v.menu.sel = i
		}
	}
	v.key(tkey{name: "enter"})
	v.key(tkey{name: "ctrl-u"})
	for _, r := range "Pairing fix" {
		v.key(tkey{name: "rune", r: r})
	}
	if cmd := v.key(tkey{name: "enter"}); cmd.config.Title == nil || *cmd.config.Title != "Pairing fix" || v.rename {
		t.Fatalf("rename: %+v", cmd)
	}
	// A queued message: Up selects it, Enter offers edit, send now and remove.
	v.apply(agentchat.Events{Seq: 30, Items: []agentchat.Item{{ID: "q9", Kind: agentchat.KindUser, Text: "later", Queued: true}}})
	v.render()
	v.key(tkey{name: "up"})
	if v.sel != "q9" {
		t.Fatalf("selected %q", v.sel)
	}
	v.key(tkey{name: "enter"})
	v.key(tkey{name: "end"})
	if cmd := v.key(tkey{name: "enter"}); cmd.op != "queued" || !cmd.remove || cmd.item != "q9" {
		t.Fatalf("remove queued: %+v", cmd)
	}
	// The stuck mark says how to get past it.
	v.info.Stuck = &agentchat.Stuck{Tool: "Bash: go test", Error: "undefined: foo", Count: 4}
	lines, _ = v.render()
	if text := screenText(lines); !strings.Contains(text, "Same error 4×") || !strings.Contains(text, "stuck") {
		t.Fatalf("stuck:\n%s", text)
	}
	for _, s := range v.spans {
		if s.key == "op:models" && s.from == 1 {
			v.key(tkey{name: "click", x: 2, y: s.y})
			break
		}
	}
	if v.menu == nil || v.menu.title != "Model" {
		t.Fatalf("tap on the stuck line: %v", v.menu)
	}
}

func TestReadKeyChatKeys(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("\x1b\r\x1b[13;2u\x1b[27;2;13~\n\x1b[200~two\r\nlines\x1b[201~\x0f\x01\x05\x0b\x1b[<64;3;4M"))
	var got []string
	for {
		k, err := readKey(in)
		if err != nil {
			break
		}
		s := k.name
		if k.name == "paste" {
			s += ":" + strings.ReplaceAll(k.text, "\r\n", "|")
		}
		got = append(got, s)
	}
	want := "alt-enter alt-enter alt-enter newline paste:two|lines ctrl-o ctrl-a ctrl-e ctrl-k wheelup"
	if strings.Join(got, " ") != want {
		t.Fatalf("keys %q, want %q", strings.Join(got, " "), want)
	}
}

func TestComposerWrapsWords(t *testing.T) {
	var c composer
	c.set("hello there world")
	lines, row, col := c.layout(8)
	var got []string
	for _, l := range lines {
		got = append(got, string(c.buf[l.from:l.to]))
	}
	if strings.Join(got, "|") != "hello |there |world" || row != 2 || col != 5 {
		t.Fatalf("lines %q, cursor %d,%d", got, row, col)
	}
	c.cur = 6 // the start of "there": on the second line
	if _, row, col = c.layout(8); row != 1 || col != 0 {
		t.Fatalf("cursor at a wrapped line's start: %d,%d", row, col)
	}
	if !c.move(-1, 8) || c.cur != 0 {
		t.Fatalf("up from the second line: %d", c.cur)
	}
}

func TestAnsweringStopsTheQuestionsTimer(t *testing.T) {
	open := func(multi bool) *chatView {
		v := chatFixture(40, 30)
		v.apply(agentchat.Events{Seq: v.seq + 1, Items: []agentchat.Item{{ID: "q", Kind: agentchat.KindRequest, Request: &agentchat.Request{
			Kind: agentchat.RequestQuestion, Title: "Fruit", State: "open", AnswerAt: time.Now().Add(65 * time.Second).UnixMilli(),
			Questions: []agentchat.Question{{ID: "q1", Header: "Fruit", Question: "Which fruit should the long shopping list start with today?", Multi: multi,
				Options: []agentchat.QOption{{Label: "Mango"}, {Label: "Apple"}}}}}}}})
		return v
	}
	press := func(v *chatView, k tkey) bool {
		before := v.answering()
		v.key(k)
		return v.stopTimer(before)
	}
	v := open(true)
	lines, _ := v.render()
	checkChatFits(t, v, lines)
	if text := strings.Join(strings.Fields(screenText(lines)), " "); !strings.Contains(text, "auto-answer in 1:0") || !strings.Contains(text, "shopping list start with today?") {
		t.Fatalf("no timer or a cut question in\n%s", text)
	}
	if press(v, tkey{name: "pgup"}) || !v.timerRuns() {
		t.Fatal("scrolling stopped the timer")
	}
	if !press(v, tkey{name: "rune", r: '2'}) || v.timerRuns() || press(v, tkey{name: "rune", r: '1'}) {
		t.Fatal("picking an option did not stop the timer once")
	}
	lines, _ = v.render()
	if !strings.Contains(screenText(lines), "waits for you") {
		t.Fatalf("not said in\n%s", screenText(lines))
	}
	if v = open(false); !press(v, tkey{name: "rune", r: 'x'}) || v.timerRuns() {
		t.Fatal("typing did not stop the timer")
	}
}

func TestChatModelMenuFollowsTheAgentsSwitch(t *testing.T) {
	v := chatFixture(60, 20)
	v.info.Models = []agentchat.Option{{ID: "opus", Name: "Opus 5.6"}, {ID: "claude-opus-4-8", Name: "Opus 4.8"}}
	v.info.ResolvedModel = "claude-opus-4-8"
	v.info.ModelSwitch = &agentchat.ModelSwitch{From: "claude-opus-5-6", To: "claude-opus-4-8"}
	v.modelsMenu()
	if v.menu.sel != 1 || v.menu.items[1].right != "•" || v.menu.items[0].right != "" {
		t.Fatalf("the menu marks %d: %+v", v.menu.sel, v.menu.items)
	}
	if v.shortModel() != "Opus 4.8" {
		t.Fatalf("short name %q", v.shortModel())
	}
	// Picking the chosen model again must reach the agent.
	if c := v.choose(v.menu.items[0]); c.op != "config" || c.config.Model == nil || *c.config.Model != "opus" {
		t.Fatalf("back to Opus 5.6: %+v", c)
	}
}
