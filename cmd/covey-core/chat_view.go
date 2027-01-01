//go:build !slim || agents || mcp

// The terminal chat screen as a pure model: the chat's items with live events and deltas applied, a timeline of wrapped messages, Markdown replies, collapsed thoughts and one-line tool steps that expand, scrolling that holds still above the bottom, the request dock, queued messages, the working and status lines, the composer with slash completion, menus, and every key and tap.
package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"covey/internal/agentchat"
	"covey/internal/cpushare"
)

// chatCmd is what a key asks the screen to do with the agent.
type chatCmd struct {
	op      string // back, send, cancel, answer, config, queued, edit-queued, cli, open-url, fetch-mcp, toggle-mcp, fetch-instructions, fetch-processes, stop-proc, fetch-limits
	text    string
	now     bool
	answer  agentchat.Answer
	config  agentchat.ConfigRequest
	item    string
	remove  bool
	enabled bool
}

// tline is one timeline line: its segments and the item it belongs to.
type tline struct {
	segs []seg
	item string
	off  int // line within the item's block
	head bool
}

type cachedItem struct {
	ver, w, depth int
	lines         [][]seg
}

// tapSpan is a part of the screen a tap acts on.
type tapSpan struct {
	y, from, to int
	key         string // a key name, or op:… for the view's own actions
}

// chatView is one chat on the terminal; render draws it and key changes it.
type chatView struct {
	painter
	width, height int
	home          string
	device        string
	deviceMode    string // the device's interaction mode, which a chat without its own follows
	cliOK         bool   // the chat may continue in its agent's own CLI from here
	now           func() time.Time

	info   agentchat.Info
	items  []agentchat.Item
	ver    map[string]int // bumped when an item changes, for the line cache
	cache  map[string]cachedItem
	seq    int64
	more   bool // earlier items exist
	loaded bool

	loadingOlder bool
	slow         bool   // the chat took more than 300 ms to load: say so
	slowOlder    bool   // so did the earlier page
	connErr      string // the last poll failed: why
	gone         bool   // the chat was deleted

	expanded map[string]bool
	verbose  bool // every step and thought shown in full (Ctrl-O with nothing selected)

	follow    bool
	anchor    string
	anchorOff int
	top       int

	sel     string // a selected step, thought or queued message
	comp    composer
	compSel int
	compOff string // completion dismissed for this text

	menu    *listMenu
	menuTop int
	msg     string
	armed   bool // Ctrl-C pressed once on an idle chat
	rename  bool
	draft   string // the composer's text while renaming

	dockReq   string
	dockQ     int
	dockPicks map[string][]string

	// Where the last render put things, for taps and scrolling.
	tl     []tline
	tlY    int
	tlN    int
	spans  []tapSpan
	dockY  map[int]int // screen row → choice number
	queueY map[int]string
	compY  map[int]string // screen row → completion
}

func newChatView(color bool, home, device string) *chatView {
	return &chatView{painter: painter{color: color}, width: 80, height: 24, home: home, device: device, now: time.Now,
		ver: map[string]int{}, cache: map[string]cachedItem{}, expanded: map[string]bool{}, follow: true, dockPicks: map[string][]string{}}
}

func (v *chatView) working() bool {
	return v.info.Status == agentchat.StatusWorking || v.info.Status == agentchat.StatusStarting
}

func (v *chatView) find(id string) int {
	for i := range v.items {
		if v.items[i].ID == id {
			return i
		}
	}
	return -1
}

func (v *chatView) bump(id string) { v.ver[id]++ }

// apply takes one events reply; false means it was out of step and the timeline must be read
// again from the start (the screen asks with seq 0).
func (v *chatView) apply(ev agentchat.Events) bool {
	if ev.Reset {
		v.items = append([]agentchat.Item(nil), ev.Items...)
		v.more = ev.More
		v.ver = map[string]int{}
		v.cache = map[string]cachedItem{}
	}
	if ev.Info != nil {
		cmds := v.info.Commands
		v.info = *ev.Info
		// The agent sends its slash commands only when they change (or on a reset).
		if !ev.Reset && ev.Info.Commands == nil {
			v.info.Commands = cmds
		}
	}
	if !ev.Reset {
		for _, it := range ev.Items {
			i := v.find(it.ID)
			switch {
			case i < 0:
				v.items = append(v.items, it)
			case v.items[i].Queued && !it.Queued:
				// A queued message the agent read moves to where it read it.
				v.items = append(v.items[:i], v.items[i+1:]...)
				v.items = append(v.items, it)
			default:
				v.items[i] = it
			}
			v.bump(it.ID)
		}
	}
	for _, d := range ev.Deltas {
		i := v.find(d.ID)
		if i < 0 {
			v.seq = 0
			return false
		}
		v.items[i].Text += d.Text
		v.items[i].Streaming = true
		v.bump(d.ID)
	}
	v.seq = ev.Seq
	v.loaded = true
	v.slow = false
	return true
}

// prepend adds an earlier page.
func (v *chatView) prepend(items []agentchat.Item, more bool) {
	var unseen []agentchat.Item
	for _, it := range items {
		if v.find(it.ID) < 0 {
			unseen = append(unseen, it)
		}
	}
	v.items = append(unseen, v.items...)
	v.more = more
}

// needOlder: the owner is within a screen of the first loaded line and more is there.
func (v *chatView) needOlder() bool {
	return v.loaded && v.more && !v.loadingOlder && len(v.items) > 0 && v.top < max(v.tlN, 1)
}

// openRequest is the newest question or permission still waiting for the owner.
func (v *chatView) openRequest() *agentchat.Item {
	for i := len(v.items) - 1; i >= 0; i-- {
		if r := v.items[i].Request; r != nil && r.State == "open" {
			return &v.items[i]
		}
	}
	return nil
}

func (v *chatView) queued() []agentchat.Item {
	var out []agentchat.Item
	for _, it := range v.items {
		if it.Queued && it.Kind == agentchat.KindUser {
			out = append(out, it)
		}
	}
	return out
}

// ---- the timeline ----

func (v *chatView) shownItem(it agentchat.Item) bool {
	if it.Queued && it.Kind == agentchat.KindUser {
		return false // shown above the box until the agent reads it
	}
	if it.Request != nil && it.Request.State == "open" {
		return false // the dock shows it until it is answered
	}
	if it.Parent != "" {
		// A subagent's steps show inside its expanded step.
		p := v.find(it.Parent)
		return p >= 0 && v.isExpanded(v.items[p].ID) && v.shownItem(v.items[p])
	}
	return true
}

func (v *chatView) depth(it agentchat.Item) int {
	d := 0
	for it.Parent != "" && d < 4 {
		p := v.find(it.Parent)
		if p < 0 {
			break
		}
		it = v.items[p]
		d++
	}
	return d
}

func (v *chatView) isExpanded(id string) bool {
	if e, ok := v.expanded[id]; ok {
		return e
	}
	return v.verbose
}

func expandable(it agentchat.Item) bool {
	switch it.Kind {
	case agentchat.KindTool:
		return true
	case agentchat.KindThought:
		return strings.TrimSpace(it.Text) != ""
	}
	return false
}

// timeline is every line of the shown items at width w.
func (v *chatView) timeline(w int) []tline {
	var out []tline
	prev := ""
	for _, it := range v.items {
		if !v.shownItem(it) {
			continue
		}
		d := v.depth(it)
		c, ok := v.cache[it.ID]
		if !ok || c.ver != v.ver[it.ID]+boolInt(v.isExpanded(it.ID))<<20 || c.w != w || c.depth != d {
			c = cachedItem{ver: v.ver[it.ID] + boolInt(v.isExpanded(it.ID))<<20, w: w, depth: d}
			c.lines = v.itemLines(it, max(w-2*d, 12))
			if d > 0 {
				pad := seg{strings.Repeat("  ", d), ""}
				for i, l := range c.lines {
					c.lines[i] = append([]seg{pad}, l...)
				}
			}
			v.cache[it.ID] = c
		}
		// A blank line between turns and around replies; steps stay together.
		step := it.Kind == agentchat.KindTool || it.Kind == agentchat.KindThought
		off := 0
		if len(out) > 0 && !(step && (prev == agentchat.KindTool || prev == agentchat.KindThought)) && d == 0 {
			out = append(out, tline{item: it.ID})
			off = 1
		}
		for i, l := range c.lines {
			out = append(out, tline{segs: l, item: it.ID, off: off + i, head: i == 0})
		}
		prev = it.Kind
	}
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// itemLines draws one item at width w.
func (v *chatView) itemLines(it agentchat.Item, w int) [][]seg {
	switch it.Kind {
	case agentchat.KindUser:
		out := wrapStyled(styled(strings.TrimRight(it.Text, "\n "), "1"), w, []seg{{"› ", "1;36"}}, []seg{{"  ", ""}})
		if strings.Contains(it.Text, "\n") {
			out = nil
			for i, line := range strings.Split(strings.TrimRight(it.Text, "\n "), "\n") {
				first := []seg{{"  ", ""}}
				if i == 0 {
					first = []seg{{"› ", "1;36"}}
				}
				out = append(out, wrapStyled(styled(line, "1"), w, first, []seg{{"  ", ""}})...)
			}
		}
		for _, f := range it.Files {
			out = append(out, []seg{{"  + ", "2"}, {fitWidth(f.Name, w-4), "2"}})
		}
		return out
	case agentchat.KindText:
		lines := markdownLines(it.Text, w, "")
		if len(lines) == 0 {
			return [][]seg{{{"…", "2"}}}
		}
		return lines
	case agentchat.KindThought:
		text := strings.TrimSpace(it.Text)
		if !v.isExpanded(it.ID) || text == "" {
			label := "Thinking"
			if !it.Streaming {
				label = "Thought"
			}
			first, _, _ := strings.Cut(text, "\n")
			s := []seg{{"∴ ", "2"}, {label, "2;3"}}
			if first = oneLine(first); first != "" {
				s = append(s, seg{" · " + fitWidth(first, max(w-textWidth(label)-5, 1)), "2"})
			}
			return [][]seg{s}
		}
		out := [][]seg{{{"∴ ", "2"}, {"Thinking", "2;3"}}}
		for _, l := range markdownLines(text, w-2, "2") {
			out = append(out, append([]seg{{"  ", ""}}, l...))
		}
		return out
	case agentchat.KindTool:
		return v.toolLines(it, w)
	case agentchat.KindPlan:
		out := [][]seg{{{"Plan", "1;2"}}}
		for _, st := range it.Plan {
			mark, style := "· ", "2"
			switch st.Status {
			case "completed":
				mark, style = "✓ ", "32"
			case "in_progress":
				mark, style = "▸ ", "36"
			}
			out = append(out, wrapStyled(styled(st.Text, ""), w, []seg{{mark, style}}, []seg{{"  ", ""}})...)
		}
		return out
	case agentchat.KindRequest:
		r := it.Request
		if r == nil {
			return nil
		}
		what := "? "
		if r.Kind == agentchat.RequestPermission {
			what = "⚠ "
		}
		text := firstNonEmptyString(r.Title, "The agent asked")
		switch r.State {
		case "open":
			return wrapStyled(styled(text, "33"), w, []seg{{what, "1;33"}}, []seg{{"  ", ""}})
		case "cancelled":
			text += " · cancelled"
		case "dismissed":
			text += " · closed without an answer"
		default:
			if r.Answer != "" {
				text += " → " + oneLine(r.Answer)
			}
		}
		return wrapStyled(styled(text, "2"), w, []seg{{what, "2"}}, []seg{{"  ", ""}})
	case agentchat.KindNotice:
		if it.NoticeKind != "" {
			color := "1;36"
			if it.NoticeKind == "warning" || it.NoticeKind == "alert" {
				color = "1;33"
			}
			badge := strings.ToUpper(it.NoticeKind) + " "
			bw := textWidth(badge)
			md := markdownLines(it.Text, max(w-2, 8), "")
			if len(md) == 0 {
				return [][]seg{{{badge, color}}}
			}
			var out [][]seg
			// Re-render first line with room for the badge when it would overflow.
			if segWidth(md[0])+bw <= w {
				out = append(out, append([]seg{{badge, color}}, md[0]...))
				for _, l := range md[1:] {
					if len(l) == 0 {
						continue
					}
					out = append(out, append([]seg{{"  ", ""}}, l...))
				}
			} else {
				out = append(out, []seg{{badge, color}})
				for _, l := range md {
					if len(l) == 0 {
						continue
					}
					out = append(out, append([]seg{{"  ", ""}}, l...))
				}
			}
			return out
		}
	case agentchat.KindError:
		return wrapStyled(styled(strings.TrimSpace(it.Text), "31"), w, []seg{{"✗ ", "1;31"}}, []seg{{"  ", ""}})
	case agentchat.KindOpen:
		return [][]seg{{{"↗ ", "2"}, {fitWidth(oneLine(it.Text), w-2), "2"}}}
	}
	// Notices and anything newer than this screen.
	return wrapStyled(styled(strings.TrimSpace(it.Text), "2"), w, []seg{{"· ", "2"}}, []seg{{"  ", ""}})
}

// toolMark is a step's status sign and color.
func toolMark(status string) (string, string) {
	switch status {
	case "done", "completed":
		return "✓", "32"
	case "failed", "error":
		return "✗", "31"
	case "declined", "cancelled":
		return "⊘", "33"
	}
	return "◌", "36"
}

// looksLikePath: tool input that is a file or folder, so its last name stays visible.
func looksLikePath(s string) bool {
	return (strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/")) && !strings.ContainsAny(s, " \n")
}

func (v *chatView) tilde(p string) string {
	if v.home != "" && (p == v.home || strings.HasPrefix(p, v.home+"/")) {
		return "~" + p[len(v.home):]
	}
	return p
}

func (v *chatView) toolLines(it agentchat.Item, w int) [][]seg {
	t := it.Tool
	if t == nil {
		t = &agentchat.Tool{Name: "Step"}
	}
	mark, style := toolMark(t.Status)
	title := oneLine(firstNonEmptyString(t.Title, t.Name, "Step"))
	if it.Agent != nil && it.Agent.Type != "" && !strings.Contains(title, it.Agent.Type) {
		title += " (" + it.Agent.Type + ")"
	}
	input := oneLine(t.Input)
	if strings.Contains(title, input) {
		input = ""
	}
	room := w - 2 - textWidth(title) - 1
	head := []seg{{mark + " ", style}}
	switch {
	case input == "":
		head = append(head, seg{fitWidth(title, w-2), "1"})
	case looksLikePath(input) && room >= 8:
		head = append(head, seg{title, "1"}, seg{" " + midPath(v.tilde(input), room), "2"})
	case room >= 8:
		head = append(head, seg{title, "1"}, seg{" " + fitWidth(input, room), "2"})
	default:
		head = append(head, seg{fitWidth(title+" "+input, w-2), "1"})
	}
	if n := len(t.Diffs); n > 0 && !v.isExpanded(it.ID) {
		add, gone := 0, 0
		for _, d := range t.Diffs {
			add, gone = add+d.Added, gone+d.Gone
		}
		note := " +" + strconv.Itoa(add) + " −" + strconv.Itoa(gone)
		if segWidth(head)+textWidth(note) <= w {
			head = append(head, seg{note, "2"})
		}
	}
	out := [][]seg{head}
	if !v.isExpanded(it.ID) {
		return out
	}
	inDiff := false
	for _, d := range t.Diffs {
		inDiff = inDiff || d.Path == strings.TrimSpace(t.Input)
	}
	if strings.TrimSpace(t.Input) != "" && !inDiff {
		lead := "  "
		if t.Kind == "exec" || t.Name == "Bash" {
			lead = "  $ "
		}
		cont := strings.Repeat(" ", textWidth(lead))
		for _, l := range strings.Split(strings.TrimRight(t.Input, "\n"), "\n") {
			for i, piece := range hardWrap(l, w-textWidth(lead)) {
				p := cont
				if i == 0 {
					p = lead
				}
				out = append(out, []seg{{p, "2"}, {piece, "36"}})
			}
			lead = cont
		}
	}
	if out2 := strings.TrimRight(t.Output, "\n"); out2 != "" {
		for _, l := range strings.Split(out2, "\n") {
			for _, piece := range hardWrap(l, w-2) {
				out = append(out, []seg{{"  ", ""}, {piece, "2"}})
			}
		}
	}
	for _, d := range t.Diffs {
		out = append(out, []seg{{"  ", ""}, {midPath(v.tilde(d.Path), w-2), "1"}})
		for _, l := range strings.Split(strings.TrimRight(d.Patch, "\n"), "\n") {
			st := "2"
			switch {
			case strings.HasPrefix(l, "+"):
				st = "32"
			case strings.HasPrefix(l, "-"):
				st = "31"
			case strings.HasPrefix(l, "@@"):
				st = "36"
			}
			for _, piece := range hardWrap(l, w-2) {
				out = append(out, []seg{{"  ", ""}, {piece, st}})
			}
		}
	}
	return out
}

// ---- scrolling ----

// place finds the top line for the current anchor in lines, given n rows.
func (v *chatView) place(lines []tline, n int) {
	bottom := max(len(lines)-n, 0)
	if v.follow {
		v.top = bottom
		return
	}
	first, last := -1, -1
	for i, l := range lines {
		if l.item == v.anchor {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		v.follow, v.top = true, bottom
		return
	}
	v.top = min(first+v.anchorOff, last)
	v.top = min(max(v.top, 0), bottom)
}

// scroll moves the timeline by delta lines (negative is up).
func (v *chatView) scroll(delta int) {
	lines, n := v.tl, max(v.tlN, 1)
	bottom := max(len(lines)-n, 0)
	top := v.top + delta
	if top >= bottom {
		v.follow, v.top = true, bottom
		return
	}
	top = max(top, 0)
	v.follow, v.top = false, top
	if top < len(lines) {
		v.anchor, v.anchorOff = lines[top].item, lines[top].off
	}
}

func (v *chatView) toBottom() { v.follow = true }

// reveal scrolls so the item's first line (and as much of it as fits) is in view.
func (v *chatView) reveal(id string) {
	first, last := -1, -1
	for i, l := range v.tl {
		if l.item == id {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return
	}
	n := max(v.tlN, 1)
	switch {
	case first < v.top:
		v.scroll(first - v.top)
	case last >= v.top+n:
		v.scroll(min(last-n+1, first) - v.top)
	}
}

// ---- selection: steps, thoughts and queued messages ----

func (v *chatView) selectable() []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range v.tl {
		if l.item == "" || seen[l.item] {
			continue
		}
		seen[l.item] = true
		if i := v.find(l.item); i >= 0 && expandable(v.items[i]) {
			out = append(out, l.item)
		}
	}
	for _, q := range v.queued() {
		out = append(out, q.ID)
	}
	return out
}

func (v *chatView) moveSel(dir int) {
	list := v.selectable()
	if len(list) == 0 {
		v.sel = ""
		return
	}
	at := -1
	for i, id := range list {
		if id == v.sel {
			at = i
		}
	}
	switch {
	case at < 0 && dir < 0:
		at = len(list) - 1
	case at < 0:
		return
	default:
		at += dir
	}
	if at >= len(list) {
		v.sel = ""
		v.toBottom()
		return
	}
	v.sel = list[max(at, 0)]
	v.reveal(v.sel)
}

func (v *chatView) isQueued(id string) bool {
	i := v.find(id)
	return i >= 0 && v.items[i].Queued
}

// queuedMenu is what Enter or a tap offers for a queued message.
func (v *chatView) queuedMenu(id string) {
	i := v.find(id)
	if i < 0 {
		return
	}
	v.openMenu(&listMenu{title: "Queued: " + oneLine(v.items[i].Text), items: []menuItem{
		{label: "Edit", op: "edit-queued", value: id},
		{label: "Send now", right: "stops the step", op: "send-queued", value: id},
		{label: "Remove", op: "remove-queued", value: id},
	}})
}

// ---- keys ----

func (v *chatView) completions() []agentchat.Command {
	if v.rename || v.compOff == v.comp.text() {
		return nil
	}
	return slashMatches(v.comp.text(), v.info.Commands)
}

// boxWidth is the composer's text width (after its "› ").
func (v *chatView) boxWidth() int { return max(v.width-1-2, 8) }

// key handles one key; what needs the agent comes back as a chatCmd.
func (v *chatView) key(k tkey) chatCmd {
	if k.name != "ctrl-c" {
		v.armed = false
	}
	if k.name != "" {
		v.msg = ""
	}
	switch k.name {
	case "click":
		return v.click(k)
	case "wheelup", "wheeldown":
		d := 3
		if k.name == "wheelup" {
			d = -3
		}
		if v.menu != nil {
			v.menu.sel = min(max(v.menu.sel+d/3, 0), len(v.menu.items)-1)
			return chatCmd{}
		}
		v.scroll(d)
		return chatCmd{}
	}
	if v.menu != nil {
		return v.menuKey(k)
	}
	w := v.boxWidth()
	comps := v.completions()
	req := v.openRequest()
	switch k.name {
	case "ctrl-c":
		if v.working() {
			return chatCmd{op: "cancel"}
		}
		if v.armed {
			return v.back()
		}
		v.armed = true
		v.msg = "Press Ctrl+C again to go back to the list."
		return chatCmd{}
	case "ctrl-d":
		if v.comp.empty() && !v.rename {
			return v.back()
		}
		v.comp.del()
		return chatCmd{}
	case "esc":
		switch {
		case v.rename:
			v.rename = false
			v.comp.set(v.draft)
		case len(comps) > 0:
			v.compOff = v.comp.text()
		case v.sel != "":
			v.sel = ""
		case v.working():
			return chatCmd{op: "cancel"}
		default:
			return v.back()
		}
		return chatCmd{}
	case "pgup":
		v.scroll(-max(v.tlN-1, 1))
		return chatCmd{}
	case "pgdn":
		v.scroll(max(v.tlN-1, 1))
		return chatCmd{}
	case "tab":
		if len(comps) > 0 {
			v.complete(comps)
			return chatCmd{}
		}
		v.rootMenu()
		return chatCmd{}
	case "ctrl-o":
		if v.sel != "" && !v.isQueued(v.sel) {
			v.expanded[v.sel] = !v.isExpanded(v.sel)
		} else {
			v.verbose = !v.verbose
			v.expanded = map[string]bool{}
		}
		return chatCmd{}
	case "ctrl-r", "ctrl-l":
		return chatCmd{op: "refresh"}
	}
	// A selected step, thought or queued message.
	if v.sel != "" {
		switch k.name {
		case "up":
			v.moveSel(-1)
			return chatCmd{}
		case "down":
			v.moveSel(1)
			return chatCmd{}
		case "enter", "right", "left":
			if v.isQueued(v.sel) {
				v.queuedMenu(v.sel)
			} else if k.name == "enter" || (k.name == "right") != v.isExpanded(v.sel) {
				v.expanded[v.sel] = !v.isExpanded(v.sel)
			}
			return chatCmd{}
		case "del", "bs":
			if v.isQueued(v.sel) {
				id := v.sel
				v.sel = ""
				return chatCmd{op: "queued", item: id, remove: true}
			}
			return chatCmd{}
		case "rune", "paste":
			v.sel = "" // typing goes to the box
		default:
			return chatCmd{}
		}
	}
	// The dock: numbers answer while the box is empty.
	if req != nil && !v.rename && v.comp.empty() {
		if k.name == "rune" && k.r >= '0' && k.r <= '9' {
			return v.dockNumber(req, int(k.r-'0'))
		}
		if k.name == "enter" && req.Request.Kind == agentchat.RequestQuestion {
			return v.dockNext(req)
		}
	}
	switch k.name {
	case "up":
		switch {
		case len(comps) > 0:
			v.compSel = max(v.compSel-1, 0)
		case v.comp.move(-1, w):
		case v.comp.empty() && !v.rename:
			v.moveSel(-1)
		}
	case "down":
		switch {
		case len(comps) > 0:
			v.compSel = min(v.compSel+1, len(comps)-1)
		case v.comp.move(1, w):
		case !v.follow:
			v.scroll(3)
		}
	case "home", "ctrl-a":
		if v.comp.empty() && k.name == "home" {
			v.scroll(-len(v.tl))
		} else {
			v.comp.home(w)
		}
	case "end", "ctrl-e":
		if v.comp.empty() && k.name == "end" {
			v.toBottom()
		} else {
			v.comp.end(w)
		}
	case "left":
		v.comp.cur = max(v.comp.cur-1, 0)
	case "right":
		v.comp.cur = min(v.comp.cur+1, len(v.comp.buf))
	case "bs":
		v.comp.backspace()
	case "del":
		v.comp.del()
	case "ctrl-u":
		v.comp.killBefore()
	case "ctrl-k":
		v.comp.killAfter()
	case "ctrl-w":
		v.comp.killWord()
	case "newline", "alt-enter":
		if !v.rename {
			v.comp.insert("\n")
		}
	case "paste":
		t := k.text
		if v.rename {
			t = oneLine(t)
		}
		v.comp.insert(t)
	case "rune":
		if unicode.IsPrint(k.r) {
			v.comp.insert(string(k.r))
			v.compSel = 0
		}
	case "enter":
		if len(comps) > 0 {
			typed := strings.TrimSpace(v.comp.text())
			pick := comps[min(v.compSel, len(comps)-1)]
			if typed != "/"+pick.Name {
				v.complete(comps)
				return chatCmd{}
			}
		}
		return v.submit(req)
	}
	return chatCmd{}
}

func (v *chatView) back() chatCmd { return chatCmd{op: "back"} }

func (v *chatView) complete(comps []agentchat.Command) {
	c := comps[min(v.compSel, len(comps)-1)]
	v.comp.set("/" + c.Name + " ")
	v.compSel = 0
}

// submit is Enter with text in the box: a new name, an answer typed for a question, a local
// command or a message (queued by the agent while it works).
func (v *chatView) submit(req *agentchat.Item) chatCmd {
	text := strings.TrimSpace(v.comp.text())
	if v.rename {
		v.rename = false
		v.comp.set(v.draft)
		if text == "" || text == v.info.Title {
			return chatCmd{}
		}
		return chatCmd{op: "config", config: agentchat.ConfigRequest{Title: &text}}
	}
	if text == "" {
		return chatCmd{}
	}
	if req != nil && req.Request.Kind == agentchat.RequestQuestion {
		if q := v.dockQuestion(req); q != nil && (q.Other || len(q.Options) == 0) {
			v.comp.set("")
			v.dockPicks[q.ID] = append(v.dockPicks[q.ID], text)
			return v.dockAdvance(req)
		}
	}
	switch text {
	case "/permissions", "/approvals":
		v.comp.set("")
		v.modesMenu()
		return chatCmd{}
	case "/model":
		v.comp.set("")
		if len(v.info.Models) == 0 {
			v.msg = "No models to choose from yet."
			return chatCmd{}
		}
		v.modelsMenu()
		return chatCmd{}
	case "/effort":
		v.comp.set("")
		if len(v.modelEfforts()) == 0 {
			v.msg = "This model has no effort levels."
			return chatCmd{}
		}
		v.effortsMenu(v.currentModel(), v.modelEfforts())
		return chatCmd{}
	case "/questions":
		v.comp.set("")
		v.interactionsMenu()
		return chatCmd{}
	case "/cpu":
		v.comp.set("")
		v.cpuMenu()
		return chatCmd{}
	case "/links":
		v.comp.set("")
		v.linksMenu()
		return chatCmd{}
	case "/mcp":
		v.comp.set("")
		return chatCmd{op: "fetch-mcp"}
	case "/instructions":
		v.comp.set("")
		return chatCmd{op: "fetch-instructions"}
	case "/processes":
		v.comp.set("")
		return chatCmd{op: "fetch-processes"}
	case "/limits", "/quota":
		v.comp.set("")
		return chatCmd{op: "fetch-limits"}
	}
	v.comp.set("")
	v.compOff = ""
	v.toBottom()
	return chatCmd{op: "send", text: text}
}

// ---- the request dock ----

func (v *chatView) resetDock(req *agentchat.Item) {
	if req == nil || v.dockReq != req.ID {
		v.dockReq, v.dockQ, v.dockPicks = "", 0, map[string][]string{}
		if req != nil {
			v.dockReq = req.ID
		}
	}
}

func (v *chatView) dockQuestion(req *agentchat.Item) *agentchat.Question {
	v.resetDock(req)
	qs := req.Request.Questions
	if len(qs) == 0 {
		return nil
	}
	return &qs[min(v.dockQ, len(qs)-1)]
}

// answering is what the owner entered so far towards an open question.
func (v *chatView) answering() string {
	if v.rename {
		return ""
	}
	return v.comp.text() + "\x00" + fmt.Sprint(v.dockPicks)
}

// stopTimer: the owner typed or picked something (their entry was before), so the open
// question waits for them. True when its timer ran and the agent has to hear it.
func (v *chatView) stopTimer(before string) bool {
	req := v.openRequest()
	if req == nil || req.Request.AnswerAt <= 0 || v.rename || v.answering() == before {
		return false
	}
	req.Request.AnswerAt, req.Request.AnswerHeld = 0, true
	return true
}

func (v *chatView) timerRuns() bool {
	req := v.openRequest()
	return req != nil && req.Request.AnswerAt > 0
}

// answerTimer is the note beside an attended question: when Covey answers it, or that it waits.
func answerTimer(r *agentchat.Request, now time.Time) string {
	switch {
	case r.AnswerHeld:
		return "waits for you"
	case r.AnswerAt > 0:
		left := (max(r.AnswerAt-now.UnixMilli(), 0) + 999) / 1000
		return fmt.Sprintf("auto-answer in %d:%02d", left/60, left%60)
	}
	return ""
}

// quickQuestion: one single-choice question answers on the first pick.
func quickQuestion(r *agentchat.Request) bool {
	return len(r.Questions) == 1 && !r.Questions[0].Multi
}

func (v *chatView) dockNumber(req *agentchat.Item, n int) chatCmd {
	r := req.Request
	if r.Kind != agentchat.RequestQuestion {
		if n >= 1 && n <= len(r.Choices) {
			return chatCmd{op: "answer", answer: agentchat.Answer{Request: req.ID, Choice: r.Choices[n-1].ID}}
		}
		return chatCmd{}
	}
	if n == 0 {
		return chatCmd{op: "answer", answer: agentchat.Answer{Request: req.ID}} // dismiss
	}
	q := v.dockQuestion(req)
	if q == nil || n > len(q.Options) {
		return chatCmd{}
	}
	label := q.Options[n-1].Label
	if quickQuestion(r) {
		return chatCmd{op: "answer", answer: agentchat.Answer{Request: req.ID, Answers: map[string][]string{q.ID: {label}}}}
	}
	picks := v.dockPicks[q.ID]
	if q.Multi {
		for i, p := range picks {
			if p == label {
				v.dockPicks[q.ID] = append(picks[:i:i], picks[i+1:]...)
				return chatCmd{}
			}
		}
		v.dockPicks[q.ID] = append(picks, label)
		return chatCmd{}
	}
	v.dockPicks[q.ID] = []string{label}
	return v.dockAdvance(req)
}

// dockNext is Enter with an empty box on a question: on to the next one, or send them all.
func (v *chatView) dockNext(req *agentchat.Item) chatCmd { return v.dockAdvance(req) }

func (v *chatView) dockAdvance(req *agentchat.Item) chatCmd {
	qs := req.Request.Questions
	if v.dockQ+1 < len(qs) {
		v.dockQ++
		return chatCmd{}
	}
	answers := map[string][]string{}
	for _, q := range qs {
		if p := v.dockPicks[q.ID]; len(p) > 0 {
			answers[q.ID] = p
		}
	}
	if len(answers) == 0 {
		return chatCmd{}
	}
	return chatCmd{op: "answer", answer: agentchat.Answer{Request: req.ID, Answers: answers}}
}

type dockLine struct {
	segs   []seg
	choice int // the number a tap on it presses (0: none)
	cut    bool
}

// dockLines draws the open request in at most maxN lines; the choices always show, the
// detail gives way first.
func (v *chatView) dockLines(req *agentchat.Item, w, maxN int) []dockLine {
	r := req.Request
	var head, detail, opts []dockLine
	add := func(dst *[]dockLine, lines [][]seg, choice int) {
		for _, l := range lines {
			*dst = append(*dst, dockLine{segs: l, choice: choice})
		}
	}
	rest := []seg{{"  ", ""}}
	if r.Kind != agentchat.RequestQuestion {
		add(&head, wrapStyled(styled(firstNonEmptyString(r.Title, "The agent asks to go on"), "1;33"), w, []seg{{"⚠ ", "1;33"}}, rest), 0)
		if d := strings.TrimSpace(r.Detail); d != "" {
			for _, l := range strings.Split(d, "\n") {
				for _, piece := range hardWrap(l, w-2) {
					detail = append(detail, dockLine{segs: []seg{{"  ", ""}, {piece, "36"}}})
				}
			}
		}
		for _, d := range r.Diffs {
			note := " +" + strconv.Itoa(d.Added) + " −" + strconv.Itoa(d.Gone)
			detail = append(detail, dockLine{segs: []seg{{"  ", ""}, {midPath(v.tilde(d.Path), w-2-textWidth(note)), ""}, {note, "2"}}})
		}
		for i, c := range r.Choices {
			st := ""
			switch c.Kind {
			case "allow", "allow_always":
				st = "32"
			case "deny":
				st = "31"
			}
			add(&opts, wrapStyled(styled(c.Label, st), w, []seg{{" " + strconv.Itoa(i+1) + " ", "1"}}, []seg{{"   ", ""}}), i+1)
		}
	} else {
		q := v.dockQuestion(req)
		title := firstNonEmptyString(r.Title, "The agent asks")
		if q != nil && q.Header != "" {
			title = q.Header
		}
		if n := len(r.Questions); n > 1 {
			title += " · " + strconv.Itoa(v.dockQ+1) + " of " + strconv.Itoa(n)
		}
		line := styled(title, "1;33")
		if t := answerTimer(r, time.Now()); t != "" {
			line = append(line, styled(" · "+t, "33")...)
		}
		add(&head, wrapStyled(line, w, []seg{{"? ", "1;33"}}, rest), 0)
		if q != nil {
			add(&detail, wrapStyled(styled(q.Question, ""), w, rest, rest), 0)
			for i, o := range q.Options {
				lead := " " + strconv.Itoa(i+1) + " "
				if q.Multi {
					box := "[ ] "
					for _, p := range v.dockPicks[q.ID] {
						if p == o.Label {
							box = "[x] "
						}
					}
					lead += box
				}
				line := styled(o.Label, "")
				if o.Description != "" {
					line = append(line, styled(" · "+o.Description, "2")...)
				}
				add(&opts, wrapStyled(line, w, []seg{{lead, "1"}}, []seg{{strings.Repeat(" ", textWidth(lead)), ""}}), i+1)
			}
			var tail []string
			if q.Other || len(q.Options) == 0 {
				tail = append(tail, "or type an answer")
			}
			if !quickQuestion(r) {
				tail = append(tail, "↵ next")
				if v.dockQ == len(r.Questions)-1 {
					tail[len(tail)-1] = "↵ send"
				}
			}
			tail = append(tail, "0 dismiss")
			add(&opts, wrapStyled(styled(strings.Join(tail, " · "), "2"), w, rest, rest), 0)
		}
	}
	room := maxN - len(head) - len(opts)
	if room < len(detail) {
		if room <= 0 {
			detail = nil
		} else {
			detail = detail[:room]
			last := &detail[room-1]
			last.segs = clipSegs(append(last.segs, seg{" …", "2"}), w)
			last.cut = true
		}
	}
	out := append(append(head, detail...), opts...)
	if len(out) > maxN {
		out = out[:max(maxN, 1)]
	}
	return out
}

// ---- menus ----

func (v *chatView) openMenu(m *listMenu) {
	m.parent = v.menu
	v.menu, v.menuTop = m, 0
}

// currentModel is the option the chat is on: the chosen one, or the one its agent switched it
// to until another is picked (agentchat.ModelSwitch).
func (v *chatView) currentModel() string {
	if sw := v.info.ModelSwitch; sw != nil && !sw.Turn {
		return sw.To
	}
	return v.info.Model
}

func (v *chatView) modelName() string {
	m := firstNonEmptyString(v.info.ResolvedModel, v.info.Model)
	for _, o := range v.info.Models {
		if o.ID == v.info.Model && o.Name != "" && v.info.ResolvedModel == "" {
			m = o.Name
		}
	}
	if isDefaultWord(m) {
		return "default model"
	}
	return m
}

// shortModel is the model's short name for a narrow line: its option's name ("Opus"), or
// the exact ID without the vendor and date ("opus-4-5").
func (v *chatView) shortModel() string {
	id := v.info.Model
	if sw := v.info.ModelSwitch; sw != nil {
		id = sw.To
	}
	for _, o := range v.info.Models {
		if o.ID == id && !isDefaultWord(o.Name) {
			return o.Name
		}
	}
	m := strings.TrimPrefix(v.modelName(), "claude-")
	if i := strings.LastIndex(m, "-"); i > 0 && len(m)-i == 9 {
		if _, err := strconv.Atoi(m[i+1:]); err == nil {
			m = m[:i]
		}
	}
	return m
}

func (v *chatView) modeName() string {
	for _, o := range v.info.Modes {
		if o.ID == v.info.Mode {
			if isDefaultWord(o.Name) {
				return "Ask"
			}
			return o.Name
		}
	}
	return v.info.Mode
}

func (v *chatView) yolo() bool { return isYoloMode(v.info.Mode, v.modeName()) }

// interaction is how the chat's questions are answered: its own mode or its device's.
func (v *chatView) interaction() (mode string, own bool) {
	if v.info.Interaction != "" {
		return v.info.Interaction, true
	}
	return v.deviceMode, false
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (v *chatView) modelEfforts() []string {
	for _, o := range v.info.Models {
		if o.ID == v.currentModel() {
			return o.Efforts
		}
	}
	return nil
}

// rootMenu is Tab: the chat's settings first, then the rare actions.
func (v *chatView) rootMenu() {
	m := &listMenu{title: "Chat"}
	if len(v.info.Models) > 0 {
		m.items = append(m.items, menuItem{label: "Model", right: v.modelName(), op: "models"})
	}
	if len(v.modelEfforts()) > 0 {
		m.items = append(m.items, menuItem{label: "Effort", right: firstNonEmptyString(v.info.Effort, "default"), op: "efforts"})
	}
	mode, own := v.interaction()
	right := firstNonEmptyString(mode, "device")
	if !own && mode != "" {
		right += " (device)"
	}
	m.items = append(m.items, menuItem{label: "Questions", right: right, op: "interactions"})
	if len(v.info.Modes) > 0 {
		m.items = append(m.items, menuItem{label: "Permissions", right: v.modeName(), op: "modes"})
	}
	if v.working() {
		m.items = append(m.items, menuItem{label: "Stop the turn", op: "cancel"})
	}
	if v.info.AgentRetry > 0 || v.info.Retrying > 0 {
		m.items = append(m.items, menuItem{label: "Retry now", op: "retry-now"})
	}
	if what := v.alsoStops(); what != "" {
		m.items = append(m.items, menuItem{label: "Stop everything", right: what, op: "ask-stop-all"})
	}
	if c := v.info.Children; c != nil {
		m.items = append(m.items, menuItem{label: "Background chats", right: strconv.Itoa(c.Total), op: "fetch-children"})
	}
	if v.info.Parent != "" {
		m.items = append(m.items, menuItem{label: "Back to the chat that started it", op: "open-chat", value: v.info.Parent},
			menuItem{label: "Keep as a normal chat", op: "keep"})
	}
	m.items = append(m.items,
		menuItem{label: "Loop", right: onOff(v.info.Loop), op: "loop"},
		menuItem{label: "Failover", right: onOff(v.info.Failover), op: "failover"})
	if v.info.CPU != "" {
		right := "default"
		if v.info.CPU == cpushare.Least {
			right = "least"
		}
		m.items = append(m.items, menuItem{label: "CPU", right: right, op: "cpus"})
	}
	if !v.info.Failover { // it waits for a refresh already
		m.items = append(m.items, menuItem{label: "Continue at limit refresh", right: onOff(v.info.WaitQuota), op: "wait-quota"})
	}
	if links := extractChatLinks(v.items); len(links) > 0 {
		right := strconv.Itoa(len(links)) + " links"
		if len(links) == 1 {
			right = "1 link"
		}
		m.items = append(m.items, menuItem{label: "Links", right: right, op: "links"})
	}
	m.items = append(m.items,
		menuItem{label: "MCP servers", op: "fetch-mcp"},
		menuItem{label: "Instructions", op: "fetch-instructions"},
	)
	procRight := ""
	if v.info.Processes > 0 {
		procRight = strconv.Itoa(v.info.Processes) + " running"
	}
	m.items = append(m.items, menuItem{label: "Processes", right: procRight, op: "fetch-processes"})
	limRight := ""
	if len(v.info.Limits) > 0 {
		limRight = agentchat.FormatLimits(v.info.Limits, "", v.now(), false)
	}
	m.items = append(m.items, menuItem{label: "Usage limits", right: limRight, op: "fetch-limits"})
	if v.info.CompactNext {
		m.items = append(m.items, menuItem{label: "Do not compact next", op: "compact"})
	} else {
		m.items = append(m.items, menuItem{label: "Compact before the next message", op: "compact"})
	}
	m.items = append(m.items, menuItem{label: "Rename", op: "rename"})
	if v.cliOK && v.device == "" && !v.working() && v.info.NativeID != "" {
		m.items = append(m.items, menuItem{label: "Open in " + agentShort(v.info.Provider) + "'s own CLI", op: "cli"})
	}
	m.items = append(m.items, menuItem{label: "Back to the list", op: "back"})
	v.openMenu(m)
}

// alsoStops names what Stop everything ends besides the turn ("" when there is nothing more).
func (v *chatView) alsoStops() string {
	var parts []string
	if v.info.Background > 0 {
		parts = append(parts, helpersText(v.info))
	}
	if c := v.info.Children; c != nil && c.Working+c.Waiting > 0 {
		parts = append(parts, countOf(c.Working+c.Waiting, "background chat"))
	}
	return strings.Join(parts, ", ")
}

// switchTo shows another chat in place; the caller asks for its events again.
func (v *chatView) switchTo(info agentchat.Info) {
	v.info, v.seq, v.items = info, 0, nil
	v.ver, v.cache, v.expanded = map[string]int{}, map[string]cachedItem{}, map[string]bool{}
	v.loaded, v.gone, v.more, v.loadingOlder, v.slowOlder = false, false, false, false, false
	v.follow, v.anchor, v.anchorOff, v.top, v.sel = true, "", 0, 0, ""
	v.dockReq, v.dockQ = "", 0
	v.resetDock(nil)
}

func (v *chatView) linksMenu() {
	links := extractChatLinks(v.items)
	if len(links) == 0 {
		v.msg = "No http or https links in this chat yet."
		return
	}
	m := &listMenu{title: "Links"}
	for _, lk := range links {
		right := ""
		if lk.label != lk.url {
			right = lk.url
		}
		m.items = append(m.items, menuItem{label: lk.label, right: right, op: "open-url", url: lk.url})
	}
	v.openMenu(m)
}

func (v *chatView) modelsMenu() {
	m := &listMenu{title: "Model"}
	if sw := v.info.ModelSwitch; sw != nil {
		m.title = "Model · switched to " + strings.TrimPrefix(sw.To, "claude-")
	}
	for i, o := range v.info.Models {
		right := ""
		if o.ID == v.currentModel() {
			right, m.sel = "•", i
		}
		m.items = append(m.items, menuItem{label: firstNonEmptyString(o.Name, o.ID), right: right, op: "model", value: o.ID})
	}
	v.openMenu(m)
}

func (v *chatView) effortsMenu(model string, efforts []string) {
	m := &listMenu{title: "Effort"}
	for i, e := range efforts {
		right := ""
		if e == v.info.Effort {
			right, m.sel = "•", i
		}
		m.items = append(m.items, menuItem{label: e, right: right, op: "effort", value: model, mode: e})
	}
	v.openMenu(m)
}

func (v *chatView) interactionsMenu() {
	m := &listMenu{title: "Questions"}
	follow := "Follow the device"
	if v.deviceMode != "" {
		follow += " (now " + v.deviceMode + ")"
	}
	for i, it := range []menuItem{
		{label: follow, value: ""},
		{label: "Attended", right: "waits for you", value: agentchat.ModeAttended},
		{label: "Unattended", right: "picks the default", value: agentchat.ModeUnattended},
	} {
		it.op = "interaction"
		if it.value == v.info.Interaction {
			m.sel = i
			it.right = strings.TrimSpace(it.right + " •")
		}
		m.items = append(m.items, it)
	}
	v.openMenu(m)
}

// cpuMenu chooses the chat's share of the CPU (internal/cpushare).
func (v *chatView) cpuMenu() {
	if v.info.CPU == "" {
		v.msg = "This device cannot limit a chat's CPU."
		return
	}
	m := &listMenu{title: "CPU"}
	for i, it := range []menuItem{
		{label: "Default", right: "like everything else", value: cpushare.Default},
		{label: "Least", right: "only spare CPU", value: cpushare.Least},
	} {
		it.op = "cpu"
		if it.value == v.info.CPU {
			m.sel = i
			it.right += " •"
		}
		m.items = append(m.items, it)
	}
	v.openMenu(m)
}

func (v *chatView) modesMenu() {
	if len(v.info.Modes) == 0 {
		v.msg = "This agent has no permission modes to choose from."
		return
	}
	m := &listMenu{title: "Permissions"}
	for i, o := range v.info.Modes {
		right := ""
		if isYoloMode(o.ID, o.Name) {
			right = "no prompts"
		}
		if o.ID == v.info.Mode {
			right, m.sel = strings.TrimSpace(right+" •"), i
		}
		name := o.Name
		if isDefaultWord(name) {
			name = "Ask"
		}
		m.items = append(m.items, menuItem{label: name, right: right, op: "mode", value: o.ID})
	}
	v.openMenu(m)
}

func (v *chatView) menuKey(k tkey) chatCmd {
	m := v.menu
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
	case "up":
		move(m.sel-1, -1)
	case "down":
		move(m.sel+1, 1)
	case "home", "pgup":
		move(0, 1)
	case "end", "pgdn":
		move(len(m.items)-1, -1)
	case "enter", "right":
		if m.sel >= 0 && m.sel < len(m.items) && !m.items[m.sel].disabled {
			return v.choose(m.items[m.sel])
		}
	case "esc", "left", "tab":
		v.menu, v.menuTop = m.parent, 0
	case "ctrl-c":
		v.menu = nil
	case "rune":
		if k.r >= '1' && k.r <= '9' && int(k.r-'1') < len(m.items) && !m.items[int(k.r-'1')].disabled {
			m.sel = int(k.r - '1')
			return v.choose(m.items[m.sel])
		}
	}
	return chatCmd{}
}

// choose acts on a menu choice.
func (v *chatView) choose(it menuItem) chatCmd {
	closeAll := func() { v.menu = nil }
	str := func(s string) *string { return &s }
	switch it.op {
	case "models":
		v.modelsMenu()
	case "efforts":
		v.effortsMenu(v.currentModel(), v.modelEfforts())
	case "interactions":
		v.interactionsMenu()
	case "cpus":
		v.cpuMenu()
	case "modes":
		v.modesMenu()
	case "links":
		v.linksMenu()
	case "open-url":
		closeAll()
		return chatCmd{op: "open-url", text: it.url}
	case "fetch-mcp", "fetch-instructions", "fetch-processes", "fetch-limits", "fetch-children":
		return chatCmd{op: it.op}
	case "toggle-mcp":
		return chatCmd{op: "toggle-mcp", item: it.value, enabled: it.enabled}
	case "stop-proc":
		return chatCmd{op: "stop-proc", item: it.value}
	case "model":
		for _, o := range v.info.Models {
			if o.ID == it.value && len(o.Efforts) > 1 {
				v.effortsMenu(o.ID, o.Efforts)
				return chatCmd{}
			}
		}
		closeAll()
		if it.value == v.currentModel() {
			return chatCmd{}
		}
		return chatCmd{op: "config", config: agentchat.ConfigRequest{Model: str(it.value)}}
	case "effort":
		closeAll()
		c := agentchat.ConfigRequest{Effort: str(it.mode)}
		if it.value != v.currentModel() {
			c.Model = str(it.value)
		}
		return chatCmd{op: "config", config: c}
	case "interaction":
		closeAll()
		return chatCmd{op: "config", config: agentchat.ConfigRequest{Interaction: str(it.value)}}
	case "cpu":
		closeAll()
		if it.value == v.info.CPU {
			return chatCmd{}
		}
		return chatCmd{op: "config", config: agentchat.ConfigRequest{CPU: str(it.value)}}
	case "mode":
		closeAll()
		if it.value == v.info.Mode {
			return chatCmd{}
		}
		return chatCmd{op: "config", config: agentchat.ConfigRequest{Mode: str(it.value)}}
	case "wait-quota":
		closeAll()
		on := !v.info.WaitQuota
		return chatCmd{op: "config", config: agentchat.ConfigRequest{WaitQuota: &on}}
	case "loop", "failover":
		closeAll()
		on := !v.info.Loop
		c := agentchat.ConfigRequest{Loop: &on}
		if it.op == "failover" {
			on = !v.info.Failover
			c = agentchat.ConfigRequest{Failover: &on}
		}
		return chatCmd{op: "config", config: c}
	case "compact":
		closeAll()
		on := !v.info.CompactNext
		return chatCmd{op: "config", config: agentchat.ConfigRequest{CompactNext: &on}}
	case "rename":
		closeAll()
		v.rename, v.draft = true, v.comp.text()
		v.comp.set(v.info.Title)
	case "cancel", "retry-now", "stop-all", "keep":
		closeAll()
		return chatCmd{op: it.op}
	case "open-chat":
		closeAll()
		return chatCmd{op: it.op, item: it.value}
	case "ask-stop-all":
		v.openMenu(&listMenu{title: "Stop everything?", items: []menuItem{
			{label: "Keep them running", op: "close-menu"},
			{label: "Stop the turn and " + v.alsoStops(), op: "stop-all"}}})
	case "close-menu":
		closeAll()
	case "cli", "back":
		closeAll()
		return chatCmd{op: it.op}
	case "edit-queued":
		closeAll()
		v.sel = ""
		return chatCmd{op: "edit-queued", item: it.value}
	case "send-queued", "remove-queued":
		closeAll()
		v.sel = ""
		return chatCmd{op: "queued", item: it.value, now: it.op == "send-queued", remove: it.op == "remove-queued"}
	}
	return chatCmd{}
}

// ---- taps ----

func (v *chatView) click(k tkey) chatCmd {
	for _, s := range v.spans {
		if k.y == s.y && k.x >= s.from && k.x < s.to {
			if op, ok := strings.CutPrefix(s.key, "op:"); ok {
				v.menu = nil
				return v.choose(menuItem{op: op})
			}
			if s.key == "bottom" {
				v.toBottom()
				return chatCmd{}
			}
			return v.key(tkey{name: s.key})
		}
	}
	if v.menu != nil {
		i := k.y - v.tlY + v.menuTop
		if k.y >= v.tlY && k.y < v.tlY+v.tlN && i >= 1 && i-1 < len(v.menu.items) && !v.menu.items[i-1].disabled {
			v.menu.sel = i - 1
			return v.choose(v.menu.items[i-1])
		}
		if k.y < v.tlY || k.y >= v.tlY+v.tlN {
			v.menu = nil // a tap outside closes it
		}
		return chatCmd{}
	}
	if n, ok := v.dockY[k.y]; ok && n > 0 {
		if req := v.openRequest(); req != nil {
			return v.dockNumber(req, n)
		}
	}
	if id, ok := v.queueY[k.y]; ok {
		v.sel = id
		v.queuedMenu(id)
		return chatCmd{}
	}
	if c, ok := v.compY[k.y]; ok {
		v.comp.set("/" + c + " ")
		return chatCmd{}
	}
	if k.y >= v.tlY && k.y < v.tlY+v.tlN {
		i := v.top + k.y - v.tlY
		if i >= 0 && i < len(v.tl) && v.tl[i].item != "" {
			id := v.tl[i].item
			if j := v.find(id); j >= 0 && expandable(v.items[j]) {
				v.sel = id
				v.expanded[id] = !v.isExpanded(id)
			}
		}
	}
	return chatCmd{}
}
