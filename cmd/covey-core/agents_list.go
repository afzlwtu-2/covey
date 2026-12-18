// The full-screen `covey agents` list as a pure model: chats grouped by folder under an Active section, type-to-search, folding, a menu, a selection kept in view, and lines that fit any width from a phone's 40 columns up.
package main

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"covey/internal/agentchat"
)

type entKind int

const (
	entNew     entKind = iota // + New chat here
	entSection                // Active · 3 (not selectable)
	entFolder                 // ▸ covey  ~/@Projects/mine   12 · 2h
	entRow                    // one chat or session
	entMore                   // … 23 more
	entEmpty                  // Nothing matches (not selectable)
)

// groupPeek is how many chats an open folder shows before "… N more".
const groupPeek = 5

// quickGroup holds every Quick Chat (each has its own /tmp/chat-id-… folder).
const quickGroup = "\x00quick"

type chatGroup struct {
	key     string
	dir     string // "" for Quick chats and chats without a folder
	rows    []aiRow
	total   int // chats in the folder before searching
	updated int64
}

type listEntry struct {
	kind   entKind
	key    string
	row    aiRow
	group  *chatGroup
	label  string
	active bool // a row of the Active section
}

func (e listEntry) selectable() bool { return e.kind != entSection && e.kind != entEmpty }

// menuItem is one choice of the menu that Tab opens over the list.
type menuItem struct {
	label, right string
	op           string // new, agent, account, stop, fold, unfold, mode, quit
	dir, agent   string
	account      string
	chat         string // the chat to stop
	mode         string // the interaction mode to switch to
}

type listMenu struct {
	title  string
	items  []menuItem
	sel    int
	parent *listMenu
}

// listCmd is what a key asks the screen to do beyond moving around.
type listCmd struct {
	op   string // quit, open, new, menu, choose, refresh
	row  aiRow
	dir  string
	item menuItem
}

// tkey is one key, tap or wheel turn read from the terminal.
type tkey struct {
	name string // rune, up, down, left, right, pgup, pgdn, home, end, enter, tab, esc, bs, del, ctrl-c, ctrl-d, ctrl-u, ctrl-w, ctrl-r, ctrl-l, click, wheelup, wheeldown
	r    rune
	x, y int // 1-based cell of a click
}

type hintSpan struct {
	from, to int
	key      string
}

// agentList is the state of the screen; render draws it and key changes it.
type agentList struct {
	rows      []aiRow // newest first
	host      string
	mode      string
	cwd, home string
	color     bool
	width     int
	height    int

	query  []rune
	open   map[string]bool // folder key → shown open or closed by the owner
	full   map[string]bool // folder key → every chat shown, not just the newest
	sel    string          // key of the selected entry
	selIdx int
	top    int
	menu   *listMenu
	msg    string // one-off message, gone at the next key

	entries []listEntry
	total   int // chats before searching
	matched int
	// Where the last render put things, for taps.
	listY, listN int
	hintY        int
	hints        []hintSpan
}

func newAgentList(cwd, home string, color bool) *agentList {
	return &agentList{cwd: filepath.Clean(cwd), home: home, color: color, open: map[string]bool{}, full: map[string]bool{}, sel: "new", width: 80, height: 24}
}

// setData replaces the chats (after a refresh) and keeps the selection where it was.
func (l *agentList) setData(rows []aiRow, host, mode string) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].updated > rows[j].updated })
	l.rows, l.host = rows, host
	if mode != "" {
		l.mode = mode
	}
	l.build()
}

func rowKey(r aiRow) string {
	switch r.kind {
	case "cli":
		return "row:cli:" + r.cli.ID
	case "chat":
		return "row:chat:" + r.chat.ID
	}
	return "row:saved:" + r.agent + ":" + r.saved.NativeID
}

// isActive: working, starting or waiting in Covey, or running in a terminal.
func isActive(r aiRow) bool {
	if r.kind == "cli" {
		return true
	}
	if r.kind != "chat" {
		return false
	}
	switch r.chat.Status {
	case agentchat.StatusWorking, agentchat.StatusStarting, agentchat.StatusWaiting:
		return true
	}
	return false
}

func isQuickDir(dir string) bool {
	return strings.HasPrefix(filepath.Base(dir), "chat-id-") && filepath.Base(filepath.Dir(dir)) == "tmp"
}

func groupKey(r aiRow) string {
	if (r.kind == "chat" && r.chat.Quick) || (r.cwd != "" && isQuickDir(r.cwd)) {
		return quickGroup
	}
	if r.cwd == "" {
		return ""
	}
	return filepath.Clean(r.cwd)
}

// tilde writes dir with ~ for home.
func (l *agentList) tilde(dir string) string {
	if l.home != "" && (dir == l.home || strings.HasPrefix(dir, l.home+"/")) {
		return "~" + dir[len(l.home):]
	}
	return dir
}

func (l *agentList) matches(r aiRow, toks []string) bool {
	if len(toks) == 0 {
		return true
	}
	hay := strings.ToLower(r.title + " " + agentShort(r.agent) + " " + l.tilde(r.cwd) + " " + r.chat.Account + " " + r.cli.Account)
	if groupKey(r) == quickGroup {
		hay += " quick"
	}
	for _, t := range toks {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

func (l *agentList) filtering() bool { return strings.TrimSpace(string(l.query)) != "" }

// isOpen: the owner's choice, else the folder this terminal is in (or the newest folder
// when none of the chats is here).
func (l *agentList) isOpen(g *chatGroup, first bool, hereFound bool) bool {
	if l.filtering() {
		return true
	}
	if o, ok := l.open[g.key]; ok {
		return o
	}
	return g.key == l.cwd || (!hereFound && first)
}

// build turns the chats into the entries the screen lists.
func (l *agentList) build() {
	toks := strings.Fields(strings.ToLower(string(l.query)))
	filtering := len(toks) > 0
	var act []aiRow
	groups := map[string]*chatGroup{}
	var order []*chatGroup
	totals := map[string]int{}
	l.total, l.matched = len(l.rows), 0
	for _, r := range l.rows {
		k := groupKey(r)
		if !isActive(r) {
			totals[k]++
		}
		if !l.matches(r, toks) {
			continue
		}
		l.matched++
		if isActive(r) {
			act = append(act, r)
			continue
		}
		g := groups[k]
		if g == nil {
			g = &chatGroup{key: k, updated: r.updated}
			if k != quickGroup {
				g.dir = k
			}
			groups[k] = g
			order = append(order, g)
		}
		g.rows = append(g.rows, r)
	}
	for _, g := range order {
		g.total = totals[g.key]
	}
	// This folder first, then the most recently used.
	sort.SliceStable(order, func(i, j int) bool {
		hi, hj := order[i].key == l.cwd, order[j].key == l.cwd
		if hi != hj {
			return hi
		}
		return order[i].updated > order[j].updated
	})
	rank := func(r aiRow) int {
		switch {
		case r.kind == "chat" && r.chat.Status == agentchat.StatusWaiting:
			return 0
		case r.kind == "chat":
			return 1
		}
		return 2
	}
	sort.SliceStable(act, func(i, j int) bool { return rank(act[i]) < rank(act[j]) })

	var es []listEntry
	if !filtering {
		es = append(es, listEntry{kind: entNew, key: "new"})
	}
	if len(act) > 0 {
		es = append(es, listEntry{kind: entSection, key: "sec:active", label: "Active · " + strconv.Itoa(len(act))})
		for _, r := range act {
			es = append(es, listEntry{kind: entRow, key: rowKey(r), row: r, active: true})
		}
	}
	hereFound := groups[l.cwd] != nil
	for i, g := range order {
		es = append(es, listEntry{kind: entFolder, key: "dir:" + g.key, group: g})
		if !l.isOpen(g, i == 0, hereFound) {
			continue
		}
		shown := g.rows
		if !filtering && !l.full[g.key] && len(shown) > groupPeek+1 {
			shown = shown[:groupPeek]
		}
		for _, r := range shown {
			es = append(es, listEntry{kind: entRow, key: rowKey(r), row: r, group: g})
		}
		if len(shown) < len(g.rows) {
			es = append(es, listEntry{kind: entMore, key: "more:" + g.key, group: g, label: "… " + strconv.Itoa(len(g.rows)-len(shown)) + " more"})
		}
	}
	switch {
	case filtering && l.matched == 0:
		es = append(es, listEntry{kind: entEmpty, key: "empty", label: "Nothing matches “" + strings.TrimSpace(string(l.query)) + "”. Esc clears the search."})
	case len(l.rows) == 0:
		es = append(es, listEntry{kind: entEmpty, key: "empty", label: "No chats yet. Enter starts one."})
	}
	l.entries = es
	l.reselect()
}

// reselect finds the selected entry again after a rebuild, or the nearest one.
func (l *agentList) reselect() {
	for i, e := range l.entries {
		if e.key == l.sel && e.selectable() {
			l.selIdx = i
			return
		}
	}
	l.moveTo(min(max(l.selIdx, 0), max(len(l.entries)-1, 0)), 1)
}

// moveTo selects entry i, or the next selectable one in direction dir (then the other way).
func (l *agentList) moveTo(i, dir int) {
	if len(l.entries) == 0 {
		l.sel, l.selIdx = "", 0
		return
	}
	i = min(max(i, 0), len(l.entries)-1)
	for _, d := range []int{dir, -dir} {
		for j := i; j >= 0 && j < len(l.entries); j += d {
			if l.entries[j].selectable() {
				l.selIdx, l.sel = j, l.entries[j].key
				return
			}
		}
	}
	l.selIdx, l.sel = i, ""
}

func (l *agentList) selected() (listEntry, bool) {
	if l.selIdx < 0 || l.selIdx >= len(l.entries) || !l.entries[l.selIdx].selectable() {
		return listEntry{}, false
	}
	return l.entries[l.selIdx], true
}

// firstMatch selects the first chat after the search changed.
func (l *agentList) firstMatch() {
	if len(l.query) == 0 {
		l.sel, l.top = "new", 0
		l.build()
		return
	}
	l.build()
	for i, e := range l.entries {
		if e.kind == entRow {
			l.selIdx, l.sel = i, e.key
			l.top = 0
			return
		}
	}
	l.moveTo(0, 1)
	l.top = 0
}

// layout is the number of lines above the list, the list's lines and the lines below it.
func (l *agentList) layout() (above, n, below int) {
	compact := l.height < 10
	above, below = 2, 2
	if compact {
		above, below = 1, 1
	}
	return above, max(l.height-above-below, 1), below
}

func (l *agentList) ensureVisible(n int) {
	idx := l.selIdx
	if l.menu != nil {
		idx = l.menu.sel + 1 // below the menu's title
		count := len(l.menu.items) + 1
		l.top = min(max(l.top, idx-n+1), idx)
		l.top = min(max(l.top, 0), max(count-n, 0))
		if idx == 1 && l.top == 1 {
			l.top = 0
		}
		return
	}
	if idx < l.top {
		l.top = idx
		// Keep a section heading in view with its first chat.
		if idx > 0 && l.entries[idx-1].kind == entSection {
			l.top = idx - 1
		}
	}
	if idx >= l.top+n {
		l.top = idx - n + 1
	}
	l.top = min(max(l.top, 0), max(len(l.entries)-n, 0))
}

// key handles one key; anything the screen must do (open, quit, menus) comes back as a listCmd.
func (l *agentList) key(k tkey) listCmd {
	l.msg = ""
	_, n, _ := l.layout()
	if k.name == "click" {
		return l.click(k)
	}
	if l.menu != nil {
		return l.menuKey(k, n)
	}
	switch k.name {
	case "up":
		l.moveTo(l.selIdx-1, -1)
	case "down":
		l.moveTo(l.selIdx+1, 1)
	case "wheelup":
		l.moveTo(l.selIdx-3, -1)
	case "wheeldown":
		l.moveTo(l.selIdx+3, 1)
	case "pgup":
		l.moveTo(l.selIdx-max(n-1, 1), -1)
	case "pgdn":
		l.moveTo(l.selIdx+max(n-1, 1), 1)
	case "home":
		l.moveTo(0, 1)
	case "end":
		l.moveTo(len(l.entries)-1, -1)
	case "right":
		if e, ok := l.selected(); ok {
			switch e.kind {
			case entFolder:
				l.setOpen(e.group.key, true)
			case entMore:
				return l.activate(e)
			}
		}
	case "left":
		if e, ok := l.selected(); ok {
			switch {
			case e.kind == entFolder:
				l.setOpen(e.group.key, false)
			case e.group != nil && !e.active:
				l.sel = "dir:" + e.group.key
				l.setOpen(e.group.key, false)
			}
		}
	case "enter":
		if e, ok := l.selected(); ok {
			return l.activate(e)
		}
	case "tab":
		return listCmd{op: "menu"}
	case "esc":
		if len(l.query) > 0 {
			// Stay on the chat that was found, with its folder open.
			if e, ok := l.selected(); ok && e.group != nil {
				l.open[e.group.key] = true
				l.full[e.group.key] = true
			}
			l.query = nil
			l.build()
			return listCmd{}
		}
		return listCmd{op: "quit"}
	case "ctrl-c":
		return listCmd{op: "quit"}
	case "ctrl-d":
		if len(l.query) == 0 {
			return listCmd{op: "quit"}
		}
	case "ctrl-r":
		return listCmd{op: "refresh"}
	case "bs":
		if len(l.query) > 0 {
			l.query = l.query[:len(l.query)-1]
			l.firstMatch()
		}
	case "ctrl-u":
		l.query = nil
		l.firstMatch()
	case "ctrl-w":
		q := strings.TrimRight(string(l.query), " ")
		if i := strings.LastIndex(q, " "); i >= 0 {
			l.query = []rune(q[:i+1])
		} else {
			l.query = nil
		}
		l.firstMatch()
	case "rune":
		if unicode.IsPrint(k.r) {
			if k.r == ' ' && len(l.query) == 0 {
				return listCmd{}
			}
			l.query = append(l.query, k.r)
			l.firstMatch()
		}
	}
	return listCmd{}
}

func (l *agentList) setOpen(key string, open bool) {
	l.open[key] = open
	if !open {
		delete(l.full, key)
	}
	l.build()
}

// activate is Enter (or a tap) on an entry.
func (l *agentList) activate(e listEntry) listCmd {
	switch e.kind {
	case entNew:
		return listCmd{op: "new", dir: l.cwd}
	case entFolder:
		l.setOpen(e.group.key, !l.isOpenNow(e.group))
	case entMore:
		l.full[e.group.key] = true
		// Select the first chat that was hidden.
		first := e.group.rows[min(groupPeek, len(e.group.rows)-1)]
		l.sel = rowKey(first)
		l.build()
	case entRow:
		return listCmd{op: "open", row: e.row}
	}
	return listCmd{}
}

func (l *agentList) menuKey(k tkey, n int) listCmd {
	m := l.menu
	switch k.name {
	case "up", "wheelup":
		m.sel = max(m.sel-1, 0)
	case "down", "wheeldown":
		m.sel = min(m.sel+1, len(m.items)-1)
	case "home", "pgup":
		m.sel = 0
	case "end", "pgdn":
		m.sel = len(m.items) - 1
	case "enter", "right":
		if m.sel >= 0 && m.sel < len(m.items) {
			return listCmd{op: "choose", item: m.items[m.sel]}
		}
	case "esc", "left", "tab":
		l.menu, l.top = m.parent, 0
	case "ctrl-c":
		return listCmd{op: "quit"}
	}
	return listCmd{}
}

func (l *agentList) openMenu(m *listMenu) {
	m.parent = l.menu
	l.menu, l.top = m, 0
}

// click is a tap or a mouse click: it selects what is under it and opens it, as Enter would.
func (l *agentList) click(k tkey) listCmd {
	if k.y == l.hintY {
		for _, h := range l.hints {
			if k.x >= h.from && k.x < h.to {
				return l.key(tkey{name: h.key})
			}
		}
		return listCmd{}
	}
	i := k.y - l.listY
	if i < 0 || i >= l.listN {
		return listCmd{}
	}
	i += l.top
	if l.menu != nil {
		if i >= 1 && i-1 < len(l.menu.items) {
			l.menu.sel = i - 1
			return listCmd{op: "choose", item: l.menu.items[i-1]}
		}
		return listCmd{}
	}
	if i >= len(l.entries) || !l.entries[i].selectable() {
		return listCmd{}
	}
	l.selIdx, l.sel = i, l.entries[i].key
	return l.activate(l.entries[i])
}

// ---- drawing ----

// seg is a run of text with one SGR style ("" plain, "1" bold, "2" dim…).
type seg struct{ text, style string }

func segWidth(ss []seg) int {
	n := 0
	for _, s := range ss {
		n += textWidth(s.text)
	}
	return n
}

// paint joins the segments, padded to w cells; inverted marks the selection (with › in
// front where there are no colors).
func (l *agentList) paint(ss []seg, w int, inverted bool) string {
	if inverted && !l.color {
		ss = append([]seg{{"›", ""}}, ss...)
		if t := ss[1].text; strings.HasPrefix(t, " ") {
			ss[1].text = t[1:]
		}
	}
	var b strings.Builder
	used := 0
	for _, s := range ss {
		t := fitWidth(s.text, w-used)
		if t == "" {
			continue
		}
		used += textWidth(t)
		b.WriteString(l.sgr(s.style, inverted, t))
	}
	if inverted && used < w {
		b.WriteString(l.sgr("", true, strings.Repeat(" ", w-used)))
	}
	return b.String()
}

func (l *agentList) sgr(style string, inverted bool, t string) string {
	if !l.color {
		return t
	}
	codes := style
	if inverted {
		codes = strings.Trim(codes+";7", ";")
	}
	if codes == "" {
		return t
	}
	return "\x1b[" + codes + "m" + t + "\x1b[0m"
}

// render draws the whole screen as lines no wider than the terminal.
func (l *agentList) render() []string {
	w := max(l.width-1, 10) // the last column stays free, so nothing wraps
	above, n, below := l.layout()
	l.ensureVisible(n)
	var out []string
	if above == 2 {
		title := "Covey agents"
		if l.host != "" {
			title += " · " + l.host
		}
		right := l.mode
		out = append(out, l.line(w, []seg{{title, "1"}}, right, "2", false))
	}
	// The search box, with the number of chats on its right.
	count := strconv.Itoa(l.total) + " chats"
	if l.total == 1 {
		count = "1 chat"
	}
	var search []seg
	if len(l.query) == 0 {
		search = []seg{{"Search: ", "2"}, {"type to search", "2"}}
	} else {
		count = strconv.Itoa(l.matched) + " of " + strconv.Itoa(l.total)
		q := string(l.query)
		room := w - textWidth("Search: ") - textWidth(count) - 2
		if textWidth(q) > room {
			q = "…" + tailWidth(q, room-1)
		}
		search = []seg{{"Search: ", "2"}, {q, "1"}, {"▏", "2"}}
	}
	out = append(out, l.line(w, search, count, "2", false))
	l.listY, l.listN = len(out)+1, n
	// The list (or the menu over it).
	for i := 0; i < n; i++ {
		j := l.top + i
		var s string
		if l.menu != nil {
			s = l.menuLine(w, j)
		} else if j < len(l.entries) {
			s = l.entryLine(w, l.entries[j], j == l.selIdx)
		}
		// A sign at the edge when more is above or below.
		total := len(l.entries)
		if l.menu != nil {
			total = len(l.menu.items) + 1
		}
		if i == 0 && l.top > 0 {
			s = padTo(s, w) + l.sgr("2", false, "↑")
		} else if i == n-1 && l.top+n < total {
			s = padTo(s, w) + l.sgr("2", false, "↓")
		}
		out = append(out, s)
	}
	// What the selection is, or the last message, then the keys.
	l.hints = nil
	if l.msg != "" {
		msg := wrapWidth(l.msg, w)
		for i := 0; i < below; i++ {
			s := ""
			if i < len(msg) {
				s = l.sgr("33", false, msg[i])
				if i == below-1 && len(msg) > below {
					s = l.sgr("33", false, fitWidth(msg[i]+" "+strings.Join(msg[i+1:], " "), w))
				}
			}
			out = append(out, s)
		}
		l.hintY = 0
		return out
	}
	if below == 2 {
		out = append(out, l.sgr("2", false, fitWidth(l.detail(w), w)))
	}
	l.hintY = len(out) + 1
	out = append(out, l.hintLine(w))
	return out
}

func padTo(s string, w int) string {
	if n := textWidth(stripANSI(s)); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// line is left text and a right-aligned note; the note goes first when there is no room.
func (l *agentList) line(w int, left []seg, right, rstyle string, inverted bool) string {
	rw := textWidth(right)
	if right == "" || segWidth(left)+rw+2 > w && w-rw-2 < 12 {
		return l.paint(left, w, inverted)
	}
	lw := w - rw - 1
	clipped := clipSegs(left, lw)
	pad := lw - segWidth(clipped)
	ss := append(clipped, seg{strings.Repeat(" ", pad+1), ""}, seg{right, rstyle})
	return l.paint(ss, w, inverted)
}

// clipSegs cuts the segments to w cells with an ellipsis.
func clipSegs(ss []seg, w int) []seg {
	if segWidth(ss) <= w {
		return ss
	}
	var out []seg
	used := 0
	for _, s := range ss {
		tw := textWidth(s.text)
		if used+tw <= w-1 {
			out = append(out, s)
			used += tw
			continue
		}
		out = append(out, seg{fitWidth(s.text, w-used), s.style})
		break
	}
	return out
}

func (l *agentList) entryLine(w int, e listEntry, sel bool) string {
	switch e.kind {
	case entNew:
		ss := []seg{{"+ New chat", "1"}}
		if p := l.tilde(l.cwd); w-12 >= 8 {
			ss = append(ss, seg{"  " + midPath(p, w-12), "2"})
		}
		return l.paint(ss, w, sel)
	case entSection:
		return l.paint([]seg{{e.label, "1;2"}}, w, false)
	case entEmpty:
		return l.paint([]seg{{"  " + e.label, "2"}}, w, false)
	case entMore:
		return l.paint([]seg{{"  " + e.label, "2"}}, w, sel)
	case entFolder:
		return l.folderLine(w, e, sel)
	}
	return l.rowLine(w, e, sel)
}

func (l *agentList) groupName(g *chatGroup) (name, parent string) {
	switch {
	case g.key == quickGroup:
		return "Quick chats", ""
	case g.dir == "":
		return "No folder", ""
	}
	p := l.tilde(g.dir)
	if p == "~" || p == "/" {
		return p, ""
	}
	return filepath.Base(p), filepath.Dir(p)
}

func (l *agentList) folderLine(w int, e listEntry, sel bool) string {
	g := e.group
	mark := "▸ "
	if l.isOpenNow(g) {
		mark = "▾ "
	}
	count := strconv.Itoa(len(g.rows))
	if l.filtering() && len(g.rows) != g.total {
		count += "/" + strconv.Itoa(g.total)
	}
	right := count
	if age := shortAge(g.updated); age != "" {
		right += " · " + age
	}
	name, parent := l.groupName(g)
	room := w - 2 - textWidth(right) - 1
	if room < 6 {
		right = count
		room = w - 2 - textWidth(right) - 1
	}
	name = fitWidth(name, max(room, 1))
	ss := []seg{{mark, "2"}, {name, "1"}}
	if rest := room - textWidth(name) - 2; parent != "" && rest >= 6 {
		ss = append(ss, seg{"  " + midPath(parent, rest), "2"})
	}
	return l.line(w, ss, right, "2", sel)
}

func (l *agentList) isOpenNow(g *chatGroup) bool {
	for _, x := range l.entries {
		if x.group == g && x.kind != entFolder {
			return true
		}
	}
	return false
}

// rowState is the right-hand note of a chat: what it is doing, or how long ago it was used.
func rowState(r aiRow) (string, string) {
	switch r.kind {
	case "cli":
		return "terminal", "36"
	case "chat":
		switch r.chat.Status {
		case agentchat.StatusWaiting:
			return "needs you", "1;33"
		case agentchat.StatusWorking, agentchat.StatusStarting:
			return "working", "36"
		case agentchat.StatusError:
			return "error", "31"
		}
	}
	return shortAge(r.updated), "2"
}

func rowMark(r aiRow) string {
	switch r.kind {
	case "cli":
		return "▶ "
	case "chat":
		return "◆ "
	}
	return "○ "
}

func (l *agentList) rowLine(w int, e listEntry, sel bool) string {
	r := e.row
	state, sstyle := rowState(r)
	agent := agentShort(r.agent)
	right := strings.TrimSpace(agent + " " + state)
	lead := "  " + rowMark(r)
	room := w - textWidth(lead) - textWidth(right) - 1
	if room < 12 {
		right = state // the agent is in the line below the list
		room = w - textWidth(lead) - textWidth(right) - 1
	}
	title := firstNonEmptyString(oneLine(r.title), "new chat")
	tstyle := ""
	if r.kind == "chat" && r.chat.Unread {
		tstyle = "1"
	}
	ss := []seg{{lead, "2"}}
	if e.active && r.cwd != "" {
		// Active chats come from every folder: keep the folder's name visible.
		folder := filepath.Base(r.cwd)
		if groupKey(r) == quickGroup {
			folder = "quick"
		}
		folder = fitWidth(folder, max(room/3, 8))
		tw := room - textWidth(folder) - 3
		if tw >= 14 {
			ss = append(ss, seg{fitWidth(title, tw), tstyle}, seg{" · " + folder, "2"})
		} else {
			ss = append(ss, seg{fitWidth(title, room), tstyle})
		}
	} else {
		ss = append(ss, seg{fitWidth(title, max(room, 1)), tstyle})
	}
	pad := max(w-segWidth(ss)-textWidth(right), 1)
	ss = append(ss, seg{strings.Repeat(" ", pad), ""})
	if right != state {
		ss = append(ss, seg{agent + " ", "2"})
	}
	ss = append(ss, seg{state, sstyle})
	return l.paint(ss, w, sel)
}

func (l *agentList) menuLine(w, j int) string {
	m := l.menu
	if j == 0 {
		return l.paint([]seg{{m.title, "1"}}, w, false)
	}
	i := j - 1
	if i >= len(m.items) {
		return ""
	}
	it := m.items[i]
	label := "  " + it.label
	right := it.right
	if room := w - textWidth(label) - 2; right != "" && textWidth(right) > room {
		right = fitWidth(right, max(room, 0))
		if room < 8 {
			right = ""
		}
	}
	return l.line(w, []seg{{label, ""}}, right, "2", i == m.sel)
}

// detail says what the selected entry is, in the line under the list.
func (l *agentList) detail(w int) string {
	if l.menu != nil {
		return ""
	}
	e, ok := l.selected()
	if !ok {
		return ""
	}
	switch e.kind {
	case entNew:
		return "Start an agent in " + midPath(l.tilde(l.cwd), w-18)
	case entMore:
		name, _ := l.groupName(e.group)
		return "Show all " + strconv.Itoa(len(e.group.rows)) + " in " + name
	case entFolder:
		g := e.group
		what := strconv.Itoa(g.total) + " chats"
		if g.total == 1 {
			what = "1 chat"
		}
		if g.dir == "" {
			return what
		}
		return midPath(l.tilde(g.dir), w-textWidth(what)-3) + " · " + what
	}
	r := e.row
	kind := "Saved"
	switch r.kind {
	case "cli":
		kind = "Terminal"
		if r.cli.Remote != "" {
			kind = "SSH terminal"
		}
	case "chat":
		kind = "Covey chat"
	}
	who := agentShort(r.agent)
	if acc := firstNonEmptyString(r.chat.AccountLabel, r.chat.Account, r.cli.AccountLabel, r.cli.Account); acc != "" && acc != "default" {
		who += " (" + acc + ")"
	}
	s := kind + " · " + who
	if r.cwd != "" {
		if room := w - textWidth(s) - 3; room >= 8 {
			s += " · " + midPath(l.tilde(r.cwd), room)
		}
	}
	return s
}

// hintLine lists the keys that fit, most useful first; each can be tapped.
func (l *agentList) hintLine(w int) string {
	type hint struct{ text, key string }
	enter := hint{"↵ open", "enter"}
	esc := hint{"esc quit", "esc"}
	tab := hint{"tab menu", "tab"}
	fold := hint{"← → fold", ""}
	if l.menu != nil {
		enter, esc, tab, fold = hint{"↵ choose", "enter"}, hint{"esc back", "esc"}, hint{}, hint{}
	} else {
		if len(l.query) > 0 {
			esc = hint{"esc clear", "esc"}
		}
		if e, ok := l.selected(); ok {
			switch e.kind {
			case entNew:
				enter.text = "↵ new chat"
			case entFolder:
				enter.text = "↵ show"
				if l.isOpenNow(e.group) {
					enter.text = "↵ hide"
				}
			case entMore:
				enter.text = "↵ show all"
			}
		}
	}
	// Priority: Enter, Esc, Tab, then the arrows; shown in reading order.
	want := []hint{enter, esc, tab, fold}
	shown := map[int]bool{}
	used := 0
	for i, h := range want {
		if h.text == "" {
			continue
		}
		need := textWidth(h.text)
		if used > 0 {
			need += 3
		}
		if used+need <= w {
			shown[i] = true
			used += need
		}
	}
	var b strings.Builder
	x := 1
	for _, i := range []int{0, 2, 3, 1} {
		if !shown[i] {
			continue
		}
		h := want[i]
		if x > 1 {
			b.WriteString(l.sgr("2", false, " · "))
			x += 3
		}
		b.WriteString(l.sgr("2", false, h.text))
		if h.key != "" {
			l.hints = append(l.hints, hintSpan{x, x + textWidth(h.text), h.key})
		}
		x += textWidth(h.text)
	}
	return b.String()
}

// ---- text that fits ----

// runeWidth is the cells a rune takes: 0 for combining marks, 2 for wide East Asian
// characters and emoji, else 1.
func runeWidth(r rune) int {
	switch {
	case r == 0 || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == 0x200d || (r >= 0xfe00 && r <= 0xfe0f):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0x303e, r >= 0x3041 && r <= 0x33ff,
		r >= 0x3400 && r <= 0x4dbf, r >= 0x4e00 && r <= 0x9fff, r >= 0xa000 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1f64f,
		r >= 0x1f900 && r <= 0x1f9ff, r >= 0x1fa70 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

func textWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// fitWidth cuts s to w cells, ending in … when it was longer.
func fitWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if textWidth(s) <= w {
		return s
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := runeWidth(r)
		if used+rw > w-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + "…"
}

// tailWidth is the end of s that fits in w cells.
func tailWidth(s string, w int) string {
	r := []rune(s)
	used, i := 0, len(r)
	for i > 0 && used+runeWidth(r[i-1]) <= w {
		i--
		used += runeWidth(r[i])
	}
	return string(r[i:])
}

// midPath shortens a path from the middle, keeping its start and its last folder:
// ~/@Projects/…/mine/covey, or …/covey when even that is too long.
func midPath(p string, w int) string {
	if w <= 0 {
		return ""
	}
	if textWidth(p) <= w {
		return p
	}
	parts := strings.Split(p, "/")
	last := parts[len(parts)-1]
	if len(parts) < 2 || textWidth(last)+2 > w {
		return fitWidth(last, w)
	}
	head := parts[0] // "~", "" for /, or a relative first folder
	tail := last
	for i := len(parts) - 2; i >= 1; i-- {
		if textWidth(head+"/…/"+parts[i]+"/"+tail) > w {
			break
		}
		tail = parts[i] + "/" + tail
	}
	if s := head + "/…/" + tail; textWidth(s) <= w {
		return s
	}
	return "…/" + tail
}

// wrapWidth breaks a message into lines of at most w cells.
func wrapWidth(msg string, w int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(msg) {
		if line != "" && textWidth(line)+1+textWidth(word) > w {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += fitWidth(word, w)
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// stripANSI removes the SGR codes render adds, to measure what is on screen.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
