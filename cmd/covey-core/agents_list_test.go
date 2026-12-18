// Tests the full-screen `covey agents` list: lines fit 40 to 120 columns with hundreds of chats, folders keep their last name visible, the selection stays in view, search narrows the list, folders count their chats, and keys, taps and menus act as the help line says.
package main

import (
	"bufio"
	"fmt"
	"strings"
	"testing"
	"time"

	"covey/internal/agentchat"
)

const testHome = "/home/owner"

// manyRows is 300 chats and sessions over 30 folders (some with long names), a few
// working, waiting or running in a terminal, and Quick chats.
func manyRows() []aiRow {
	now := time.Now().UnixMilli()
	agents := []string{"claude", "codex", "agy", "qwen"}
	var rows []aiRow
	for i := 0; i < 300; i++ {
		f := i % 30
		dir := fmt.Sprintf("%s/@Projects/mine/project-%02d", testHome, f)
		if f%7 == 3 {
			dir = fmt.Sprintf("%s/@Projects/clients/a-really-long-client-workspace-name/deeply/nested/folder-with-a-long-name-%02d", testHome, f)
		}
		r := aiRow{agent: agents[i%len(agents)], cwd: dir, updated: now - int64(i)*int64(37*time.Minute/time.Millisecond),
			title: fmt.Sprintf("Chat %03d about fixing the pairing flow when the phone restarts", i)}
		switch {
		case i%3 == 0:
			r.kind = "chat"
			r.chat = agentchat.Info{ID: fmt.Sprintf("c%03d", i), Provider: r.agent, Status: agentchat.StatusIdle, NativeID: "n" + fmt.Sprint(i)}
		case i%3 == 1:
			r.kind = "saved"
			r.saved = agentchat.HistoryEntry{Provider: r.agent, NativeID: fmt.Sprintf("s%03d", i), Cwd: dir}
		default:
			r.kind = "chat"
			r.chat = agentchat.Info{ID: fmt.Sprintf("c%03d", i), Provider: r.agent, Status: agentchat.StatusSleeping, NativeID: "n" + fmt.Sprint(i)}
		}
		rows = append(rows, r)
	}
	rows[4].chat.Status, rows[4].kind = agentchat.StatusWorking, "chat"
	rows[4].chat.ID = "c004"
	rows[9].chat.Status = agentchat.StatusWaiting
	rows = append(rows, aiRow{kind: "cli", agent: "codex", cwd: testHome + "/@Projects/mine/project-02", title: "Busy elsewhere", updated: now,
		cli: agentchat.CLISession{ID: "t1", PID: 42, Provider: "codex"}})
	for i := 0; i < 12; i++ {
		rows = append(rows, aiRow{kind: "chat", agent: "claude", cwd: fmt.Sprintf("/tmp/chat-id-%07d", i), title: "Quick question " + fmt.Sprint(i),
			updated: now - int64(i)*int64(time.Hour/time.Millisecond), chat: agentchat.Info{ID: fmt.Sprintf("q%d", i), Quick: true, Status: agentchat.StatusIdle}})
	}
	return rows
}

func testList(cwd string, w, h int, color bool) *agentList {
	l := newAgentList(cwd, testHome, color)
	l.width, l.height = w, h
	l.setData(manyRows(), "probook", agentchat.ModeAttended)
	return l
}

// checkFits fails when a rendered line is wider than the terminal or the screen is taller.
func checkFits(t *testing.T, l *agentList, lines []string) {
	t.Helper()
	if len(lines) > l.height {
		t.Errorf("%d lines on a %d-line screen", len(lines), l.height)
	}
	for _, s := range lines {
		if n := textWidth(stripANSI(s)); n > l.width {
			t.Errorf("line of %d cells at width %d: %q", n, l.width, stripANSI(s))
		}
	}
}

func screenText(lines []string) string {
	var b strings.Builder
	for _, s := range lines {
		b.WriteString(strings.TrimRight(stripANSI(s), " ") + "\n")
	}
	return b.String()
}

func TestAgentListFitsEveryWidth(t *testing.T) {
	here := testHome + "/@Projects/mine/project-05"
	for _, w := range []int{40, 44, 60, 80, 100, 120} {
		for _, h := range []int{8, 14, 24, 50} {
			for _, color := range []bool{false, true} {
				l := testList(here, w, h, color)
				checkFits(t, l, l.render())
				if h == 24 {
					// Every folder open and whole: over 300 entries.
					for _, e := range l.entries {
						if e.kind == entFolder {
							l.open[e.group.key], l.full[e.group.key] = true, true
						}
					}
					l.build()
					if len(l.entries) < 300 {
						t.Fatalf("%d entries with every folder open", len(l.entries))
					}
				}
				// Walk the whole list: every screen fits and the selection is always on it.
				for i := 0; i < 120; i++ {
					l.key(tkey{name: "pgdn"})
					l.key(tkey{name: "up"})
					lines := l.render()
					checkFits(t, l, lines)
					if l.selIdx < l.top || l.selIdx >= l.top+l.listN {
						t.Fatalf("w%d h%d: selection %d off screen (top %d, %d lines)", w, h, l.selIdx, l.top, l.listN)
					}
				}
				// Open every folder and fit again, also with the menu over the list.
				l.key(tkey{name: "tab"})
				checkFits(t, l, l.render())
			}
		}
	}
}

func TestAgentListGroupsByFolder(t *testing.T) {
	here := testHome + "/@Projects/mine/project-05"
	l := testList(here, 44, 40, false)
	out := screenText(l.render())
	t.Logf("44 columns:\n%s", out)
	// This folder first and open, at most five chats and a "more" row; the rest closed.
	var folders []listEntry
	for _, e := range l.entries {
		if e.kind == entFolder {
			folders = append(folders, e)
		}
	}
	if len(folders) != 31 { // 30 projects and Quick chats
		t.Fatalf("folders: %d", len(folders))
	}
	if folders[0].group.key != here {
		t.Fatalf("first folder %q, want this one", folders[0].group.key)
	}
	if !strings.Contains(out, "▾ project-05") || !strings.Contains(out, "▸ project-") || !strings.Contains(out, "… 5 more") {
		t.Fatalf("folders:\n%s", out)
	}
	// Counts: project-05 has ten chats; Quick chats are one folder of twelve.
	for _, e := range folders {
		switch e.group.key {
		case here:
			if e.group.total != 10 || len(e.group.rows) != 10 {
				t.Fatalf("project-05 counts %d/%d", len(e.group.rows), e.group.total)
			}
		case quickGroup:
			if e.group.total != 12 {
				t.Fatalf("quick chats %d", e.group.total)
			}
		}
	}
	// Active on top: the waiting chat before the working one and the terminal.
	if !strings.Contains(out, "Active · 3") {
		t.Fatalf("no Active section:\n%s", out)
	}
	act := l.entries[2:5]
	if act[0].row.chat.Status != agentchat.StatusWaiting || act[2].row.kind != "cli" {
		t.Fatalf("active order: %+v", act)
	}
	// Long folders keep their last folder name.
	for _, w := range []int{40, 44, 60} {
		l := testList(testHome+"/@Projects/clients/a-really-long-client-workspace-name/deeply/nested/folder-with-a-long-name-03", w, 30, false)
		out := screenText(l.render())
		if !strings.Contains(out, "folder-with-a-long-name-03") && !strings.Contains(out, "folder-with-a-long-name…") {
			t.Fatalf("w%d lost the last folder:\n%s", w, out)
		}
		for l.selected(); l.entries[l.selIdx].kind != entFolder; {
			l.key(tkey{name: "down"})
		}
		if !strings.Contains(l.detail(w-1), "folder-with-a-long-name-03") {
			t.Fatalf("w%d detail lost the last folder: %q", w, l.detail(w-1))
		}
	}
	l = testList(here, 100, 30, false)
	t.Logf("100 columns:\n%s", screenText(l.render()))
}

func TestAgentListSearchAndKeys(t *testing.T) {
	here := testHome + "/@Projects/mine/project-05"
	l := testList(here, 60, 20, false)
	if l.sel != "new" {
		t.Fatalf("starts on %q", l.sel)
	}
	if cmd := l.key(tkey{name: "enter"}); cmd.op != "new" || cmd.dir != here {
		t.Fatalf("enter on New chat: %+v", cmd)
	}
	for _, r := range "chat 017" {
		l.key(tkey{name: "rune", r: r})
	}
	out := screenText(l.render())
	if l.matched != 1 || !strings.Contains(out, "1 of 313") || !strings.Contains(out, "Chat 017") || strings.Contains(out, "Chat 018") {
		t.Fatalf("search:\n%s", out)
	}
	if cmd := l.key(tkey{name: "enter"}); cmd.op != "open" || cmd.row.chat.ID != "c017" {
		t.Fatalf("enter on a match: %+v", cmd)
	}
	// Folder names match too; the count shows matches of the folder's total.
	l.key(tkey{name: "ctrl-u"})
	for _, r := range "project-07 codex" {
		l.key(tkey{name: "rune", r: r})
	}
	out = screenText(l.render())
	if !strings.Contains(out, "▾ project-07") || !strings.Contains(out, "5/10") {
		t.Fatalf("folder search:\n%s", out)
	}
	// Nothing found says so; Esc clears, then quits.
	l.key(tkey{name: "rune", r: 'z'})
	if out = screenText(l.render()); !strings.Contains(out, "Nothing matches") {
		t.Fatalf("no match:\n%s", out)
	}
	l.key(tkey{name: "bs"})
	l.key(tkey{name: "down"})
	found := l.sel
	if l.key(tkey{name: "esc"}).op != "" || len(l.query) != 0 {
		t.Fatal("esc should clear the search first")
	}
	if l.sel != found {
		t.Fatalf("esc moved the selection from the chat found (%q) to %q", found, l.sel)
	}
	if l.key(tkey{name: "esc"}).op != "quit" {
		t.Fatal("esc on an empty search quits")
	}
	// Folding: right opens a closed folder, left from a chat closes its folder.
	l = testList(here, 60, 20, false)
	var closed int
	for i, e := range l.entries {
		if e.kind == entFolder && e.group.key != here {
			closed = i
			break
		}
	}
	l.moveTo(closed, 1)
	key := l.sel
	l.key(tkey{name: "right"})
	if l.entries[l.selIdx+1].kind != entRow {
		t.Fatal("right did not open the folder")
	}
	l.key(tkey{name: "down"})
	l.key(tkey{name: "left"})
	if l.sel != key || l.entries[l.selIdx+1].kind == entRow {
		t.Fatalf("left from a chat: on %q", l.sel)
	}
	// More shows the rest of an open folder.
	for i, e := range l.entries {
		if e.kind == entMore {
			l.moveTo(i, 1)
			break
		}
	}
	before := len(l.entries)
	l.key(tkey{name: "enter"})
	if len(l.entries) != before+4 || l.entries[l.selIdx].kind != entRow {
		t.Fatalf("more: %d → %d entries", before, len(l.entries))
	}
	// PgDn and End keep the selection on screen.
	l.key(tkey{name: "end"})
	l.render()
	if l.selIdx < l.top || l.selIdx >= l.top+l.listN {
		t.Fatal("end: selection off screen")
	}
	// A refresh keeps the selection on the same chat.
	l.key(tkey{name: "home"})
	l.key(tkey{name: "down"})
	l.key(tkey{name: "down"})
	sel := l.sel
	rows := manyRows()
	rows[0], rows[1] = rows[1], rows[0]
	l.setData(rows, "probook", "")
	if l.sel != sel {
		t.Fatalf("refresh moved the selection to %q from %q", l.sel, sel)
	}
}

func TestAgentListTapsAndMenu(t *testing.T) {
	here := testHome + "/@Projects/mine/project-05"
	l := testList(here, 44, 16, false)
	l.render()
	// Tap the first chat of this folder: it opens.
	var y int
	for i, e := range l.entries {
		if e.kind == entRow && !e.active {
			y = l.listY + i - l.top
			break
		}
	}
	if cmd := l.key(tkey{name: "click", x: 5, y: y}); cmd.op != "open" {
		t.Fatalf("tap on a chat: %+v", cmd)
	}
	// The help line names the keys that fit and each can be tapped.
	lines := l.render()
	help := stripANSI(lines[len(lines)-1])
	if !strings.Contains(help, "↵ open") || !strings.Contains(help, "esc quit") {
		t.Fatalf("help line %q", help)
	}
	x := strings.Index(help, "esc quit")
	x = len([]rune(help[:x])) + 1
	if cmd := l.key(tkey{name: "click", x: x, y: l.hintY}); cmd.op != "quit" {
		t.Fatalf("tap on esc quit: %+v", cmd)
	}
	// Tab asks for the menu; a menu's choices come back to the screen.
	if l.key(tkey{name: "tab"}).op != "menu" {
		t.Fatal("tab")
	}
	l.openMenu(&listMenu{title: "Menu", items: []menuItem{{label: "New chat in project-05", op: "new", dir: here}, {label: "Quit", op: "quit"}}})
	out := screenText(l.render())
	if !strings.Contains(out, "Menu") || !strings.Contains(out, "esc back") {
		t.Fatalf("menu:\n%s", out)
	}
	l.key(tkey{name: "down"})
	if cmd := l.key(tkey{name: "enter"}); cmd.op != "choose" || cmd.item.op != "quit" {
		t.Fatalf("menu enter: %+v", cmd)
	}
	l.key(tkey{name: "esc"})
	if l.menu != nil {
		t.Fatal("esc should close the menu")
	}
	// Wheel turns move the selection.
	l.moveTo(0, 1)
	l.key(tkey{name: "wheeldown"})
	if l.selIdx < 3 {
		t.Fatalf("wheel: %d", l.selIdx)
	}
	// A message replaces the help until the next key.
	l.msg = "That chat is working in Covey. Open it in Covey, or stop it there, then try again."
	out = screenText(l.render())
	if !strings.Contains(out, "That chat is working") {
		t.Fatalf("message:\n%s", out)
	}
	checkFits(t, l, l.render())
	l.key(tkey{name: "down"})
	if l.msg != "" {
		t.Fatal("the message should go at the next key")
	}
}

func TestReadKey(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("\x1b[A\x1b[B\x1bOC\x1b[5~\x1b[<0;7;9M\x1b[<0;7;9m\x1b[<65;1;1Mé\r\t\x7f\x1b\x1b\x03"))
	var got []string
	for {
		k, err := readKey(in)
		if err != nil {
			break
		}
		s := k.name
		switch k.name {
		case "click":
			s += fmt.Sprintf("@%d,%d", k.x, k.y)
		case "rune":
			s = string(k.r)
		}
		got = append(got, s)
	}
	want := "up down right pgup click@7,9  wheeldown é enter tab bs esc esc ctrl-c"
	if strings.Join(got, " ") != want {
		t.Fatalf("keys %q, want %q", strings.Join(got, " "), want)
	}
}

func TestMidPath(t *testing.T) {
	for _, c := range []struct {
		in   string
		w    int
		want string
	}{
		{"~/@Projects/mine/covey", 40, "~/@Projects/mine/covey"},
		{"~/@Projects/mine/covey", 16, "~/…/mine/covey"},
		{"~/@Projects/mine/covey", 10, "~/…/covey"},
		{"~/@Projects/mine/covey", 7, "…/covey"},
		{"/data/data/com.termux/files/home/work/app", 20, "/…/home/work/app"},
	} {
		if got := midPath(c.in, c.w); got != c.want || textWidth(got) > c.w {
			t.Errorf("midPath(%q, %d) = %q, want %q", c.in, c.w, got, c.want)
		}
	}
	if w := textWidth("日本語"); w != 6 {
		t.Fatalf("wide text width %d", w)
	}
	if s := fitWidth("日本語のタイトル", 7); textWidth(s) > 7 {
		t.Fatalf("fitWidth wide: %q", s)
	}
}
