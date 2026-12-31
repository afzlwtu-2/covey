//go:build !slim || agents || mcp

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
	op           string // new, agent, account, stop, fold, unfold, mode, quit, ...
	dir, agent   string
	account      string
	chat         string // the chat to stop or remove
	mode         string // the interaction or permission mode
	value        string // the choice's value (model, effort, device, MCP server, etc.)
	url          string // safe link to open
	quick        bool   // start in a temporary Quick Chat folder
	enabled      bool   // toggle state (e.g. MCP server)
	disabled     bool   // informational row, cannot be chosen
	row          *aiRow // the entry to open in its agent's own CLI
}

type listMenu struct {
	title       string
	items       []menuItem
	sel         int
	parent      *listMenu
	searchable  bool
	placeholder string
	kind        string // dir-find, dir-browse, new-chat, etc.
	query       []rune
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
	name string // rune, paste, up, down, left, right, pgup, pgdn, home, end, enter, newline, alt-enter, tab, esc, bs, del, ctrl-a, ctrl-c, ctrl-d, ctrl-e, ctrl-k, ctrl-o, ctrl-u, ctrl-w, ctrl-r, ctrl-l, click, wheelup, wheeldown
	r    rune
	x, y int    // 1-based cell of a click
	text string // what was pasted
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
	painter
	width  int
	height int

	query  []rune
	open   map[string]bool // folder key → shown open or closed by the owner
	full   map[string]bool // folder key → every chat shown, not just the newest
	pinned map[string]bool // pinned folders from the agent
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
	return &agentList{cwd: filepath.Clean(cwd), home: home, painter: painter{color: color}, open: map[string]bool{}, full: map[string]bool{}, pinned: map[string]bool{}, sel: "new", width: 80, height: 24}
}

func (l *agentList) setPinned(dirs []string) {
	l.pinned = map[string]bool{}
	for _, d := range dirs {
		if d = strings.TrimSpace(d); d != "" {
			l.pinned[filepath.Clean(d)] = true
		}
	}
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
	// This folder first, then pinned folders, then the most recently used.
	sort.SliceStable(order, func(i, j int) bool {
		hi, hj := order[i].key == l.cwd, order[j].key == l.cwd
		if hi != hj {
			return hi
		}
		pi, pj := l.pinned[order[i].key], l.pinned[order[j].key]
		if pi != pj {
			return pi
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
	switch k.name {
	case "newline", "alt-enter":
		k.name = "enter"
	case "paste":
		if l.menu != nil {
			return l.menuKey(k, n)
		}
		// A paste types into the search, on one line.
		for _, r := range oneLine(k.text) {
			l.key(tkey{name: "rune", r: r})
		}
		return listCmd{}
	}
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
	move := func(next, dir int) {
		if len(m.items) == 0 {
			m.sel = 0
			return
		}
		next = min(max(next, 0), len(m.items)-1)
		for _, d := range []int{dir, -dir} {
			for j := next; j >= 0 && j < len(m.items); j += d {
				if !m.items[j].disabled {
					m.sel = j
					return
				}
			}
		}
		m.sel = next
	}
	switch k.name {
	case "up", "wheelup":
		move(m.sel-1, -1)
	case "down", "wheeldown":
		move(m.sel+1, 1)
	case "home", "pgup":
		move(0, 1)
	case "end", "pgdn":
		move(len(m.items)-1, -1)
	case "enter", "right":
		if k.name == "right" && m.searchable {
			return listCmd{}
		}
		if m.sel >= 0 && m.sel < len(m.items) && !m.items[m.sel].disabled {
			return listCmd{op: "choose", item: m.items[m.sel]}
		}
	case "esc":
		if m.searchable && len(m.query) > 0 {
			m.query = nil
			m.sel = 0
			return listCmd{op: "menu-filter"}
		}
		l.menu, l.top = m.parent, 0
	case "left", "tab":
		if k.name == "left" && m.searchable {
			return listCmd{}
		}
		l.menu, l.top = m.parent, 0
	case "ctrl-c":
		return listCmd{op: "quit"}
	case "bs":
		if m.searchable && len(m.query) > 0 {
			m.query = m.query[:len(m.query)-1]
			m.sel = 0
			return listCmd{op: "menu-filter"}
		}
		if m.kind == "dir-browse" {
			return listCmd{op: "dir-up"}
		}
	case "ctrl-u":
		if m.searchable && len(m.query) > 0 {
			m.query = nil
			m.sel = 0
			return listCmd{op: "menu-filter"}
		}
	case "ctrl-w":
		if m.searchable && len(m.query) > 0 {
			q := strings.TrimRight(string(m.query), " ")
			if i := strings.LastIndex(q, " "); i >= 0 {
				m.query = []rune(q[:i+1])
			} else {
				m.query = nil
			}
			m.sel = 0
			return listCmd{op: "menu-filter"}
		}
	case "paste":
		if m.searchable {
			m.query = append(m.query, []rune(oneLine(k.text))...)
			m.sel = 0
			return listCmd{op: "menu-filter"}
		}
	case "rune":
		if m.searchable {
			if unicode.IsPrint(k.r) {
				m.query = append(m.query, k.r)
				m.sel = 0
				return listCmd{op: "menu-filter"}
			}
			return listCmd{}
		}
		if k.r >= '1' && k.r <= '9' {
			idx := int(k.r - '1')
			if idx < len(m.items) && !m.items[idx].disabled {
				m.sel = idx
				return listCmd{op: "choose", item: m.items[idx]}
			}
		}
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
		if i >= 1 && i-1 < len(l.menu.items) && !l.menu.items[i-1].disabled {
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
	if l.pinned[g.key] {
		name = "★ " + name
	}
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

func (l *agentList) menuLine(w, j int) string { return l.painter.menuLine(l.menu, w, j) }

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
	var meta []string
	if acc := firstNonEmptyString(r.chat.AccountLabel, r.chat.Account, r.cli.AccountLabel, r.cli.Account); acc != "" && acc != "default" {
		meta = append(meta, acc)
	}
	if r.kind == "chat" {
		if m := firstNonEmptyString(r.chat.ResolvedModel, r.chat.Model); m != "" && !isDefaultWord(m) {
			meta = append(meta, m)
		}
		if isYoloMode(r.chat.Mode, r.chat.Mode) {
			meta = append(meta, "YOLO")
		}
	}
	if len(meta) > 0 {
		who += " (" + strings.Join(meta, " · ") + ")"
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
		switch {
		case l.menu.searchable:
			enter, esc, tab, fold = hint{"↵ choose", "enter"}, hint{"esc back", "esc"}, hint{"type to search", ""}, hint{}
		case l.menu.kind == "dir-browse":
			enter, esc, tab, fold = hint{"↵ open", "enter"}, hint{"esc back", "esc"}, hint{"⌫ parent", "bs"}, hint{}
		default:
			enter, esc, tab, fold = hint{"↵ choose", "enter"}, hint{"esc back", "esc"}, hint{"1-9 pick", ""}, hint{}
		}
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

// stripANSI removes the SGR and OSC codes render adds, to measure what is on screen.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) {
			if s[i+1] == '[' {
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				i = j
				continue
			}
			if s[i+1] == ']' {
				j := i + 2
				for j < len(s) {
					if s[j] == 0x07 {
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j++
						break
					}
					j++
				}
				i = j
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
