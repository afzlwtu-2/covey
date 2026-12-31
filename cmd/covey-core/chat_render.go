//go:build !slim || agents || mcp

// Draws the terminal chat screen: the title, the timeline (or a menu over it), the request dock, queued messages, the working and status lines, the settings line, slash completions, the message box with its cursor and the help line, all fitted to the terminal from 40 columns up.
package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentchat"
)

// render draws the whole screen; the cursor is where the box's cursor shows, if anywhere.
func (v *chatView) render() ([]string, *[2]int) {
	w := max(v.width-1, 10) // the last column stays free, so nothing wraps
	h := max(v.height, 6)
	v.spans, v.dockY, v.queueY, v.compY = nil, map[int]int{}, map[int]string{}, map[int]string{}

	hint := v.hintLines(w)
	info := v.infoLine(w, 0)
	rem := h - len(hint)
	if info != "" {
		rem-- // the settings line
	}
	tmin := 3
	if h < 14 {
		tmin = 1
	}
	box, row, col := v.boxLines(w, min(max(h/4, 1), 8))
	rem -= len(box)
	headerOn := rem-1 > tmin+2
	if headerOn {
		rem--
	}
	take := func(lines int, cap int) int { return max(min(lines, cap, rem-tmin), 0) }
	status := v.statusLines(w)
	status = status[:take(len(status), 4)]
	rem -= len(status)
	comps := v.completions()
	compN := take(len(comps), 5)
	rem -= compN
	var dock []dockLine
	if req := v.openRequest(); req != nil && v.menu == nil {
		dock = v.dockLines(req, w, max(rem-tmin, 2))
		rem -= len(dock)
	}
	queued := v.queued()
	queueN := take(len(queued), 3)
	rem -= queueN
	n := max(rem, 0)

	var out []string
	if headerOn {
		out = append(out, v.headerLine(w))
	}
	v.tlY, v.tlN = len(out)+1, n
	out = append(out, v.timelineRows(w, n)...)
	for _, d := range dock {
		if d.choice > 0 {
			v.dockY[len(out)+1] = d.choice
		}
		out = append(out, v.paint(d.segs, w, false))
	}
	for i := 0; i < queueN; i++ {
		q := queued[i]
		y := len(out) + 1
		if i == queueN-1 && queueN < len(queued) {
			out = append(out, v.paint([]seg{{"  … " + strconv.Itoa(len(queued)-i) + " more queued", "2"}}, w, false))
			break
		}
		v.queueY[y] = q.ID
		out = append(out, v.paint([]seg{{"⏸ queued · ", "2;33"}, {oneLine(q.Text), ""}}, w, v.sel == q.ID))
	}
	for _, s := range status {
		if s.key != "" {
			v.spans = append(v.spans, tapSpan{y: len(out) + 1, from: 1, to: w + 1, key: s.key})
		}
		out = append(out, v.paint(s.segs, w, false))
	}
	if info != "" {
		out = append(out, v.infoLine(w, len(out)+1))
	}
	if compN > 0 {
		from := min(max(v.compSel-compN+1, 0), len(comps)-compN)
		for i := from; i < from+compN; i++ {
			c := comps[i]
			v.compY[len(out)+1] = c.Name
			ss := []seg{{"/" + c.Name, "1"}}
			if c.Description != "" {
				ss = append(ss, seg{"  " + oneLine(c.Description), "2"})
			}
			out = append(out, v.paint(ss, w, i == v.compSel))
		}
	}
	boxY := len(out) + 1
	out = append(out, box...)
	var cursor *[2]int
	if v.menu == nil && v.sel == "" {
		cursor = &[2]int{3 + col, boxY + row}
	}
	hintY := len(out) + 1
	for i, l := range hint {
		out = append(out, l.text)
		for _, s := range l.spans {
			s.y = hintY + i
			v.spans = append(v.spans, s)
		}
	}
	return out, cursor
}

func (v *chatView) headerLine(w int) string {
	title := firstNonEmptyString(oneLine(v.info.Title), "New chat")
	right := agentShort(v.info.Provider)
	if v.info.Cwd != "" {
		folder := filepath.Base(v.info.Cwd)
		if v.info.Quick {
			folder = "quick"
		}
		right = strings.TrimSpace(right + " · " + fitWidth(folder, max(w/3, 8)))
	}
	if v.gone {
		right = "deleted"
	}
	return v.line(w, []seg{{"◆ ", "36"}, {title, "1"}}, right, "2", false)
}

// timelineRows is the timeline's part on screen, or the menu over it.
func (v *chatView) timelineRows(w, n int) []string {
	rows := make([]string, 0, n)
	if v.menu != nil {
		m := v.menu
		idx, count := m.sel+1, len(m.items)+1
		v.menuTop = min(max(v.menuTop, idx-n+1), idx)
		v.menuTop = min(max(v.menuTop, 0), max(count-n, 0))
		if idx == 1 && v.menuTop == 1 {
			v.menuTop = 0
		}
		for i := 0; i < n; i++ {
			s := v.menuLine(m, w, v.menuTop+i)
			if i == 0 && v.menuTop > 0 {
				s = padTo(s, w) + v.sgr("2", false, "↑")
			} else if i == n-1 && v.menuTop+n < count {
				s = padTo(s, w) + v.sgr("2", false, "↓")
			}
			rows = append(rows, s)
		}
		v.tl = v.timeline(w)
		return rows
	}
	lines := v.timeline(w)
	switch {
	case !v.loaded && v.slow:
		lines = []tline{{segs: []seg{{"Loading the chat…", "2"}}}}
	case v.loaded && len(lines) == 0:
		lines = []tline{{segs: []seg{{"No messages yet. Write one below.", "2"}}}}
	}
	v.tl = lines
	v.place(lines, n)
	for i := 0; i < n; i++ {
		j := v.top + i
		s := ""
		if j < len(lines) {
			l := lines[j]
			s = v.paint(l.segs, w, l.head && l.item == v.sel && v.sel != "")
		}
		if i == 0 && v.loadingOlder && v.slowOlder {
			s = v.paint([]seg{{"Loading earlier messages…", "2"}}, w, false)
		}
		if i == 0 && v.top > 0 {
			s = padTo(s, w) + v.sgr("2", false, "↑")
		} else if i == n-1 && v.top+n < len(lines) {
			s = padTo(s, w) + v.sgr("1;36", false, "↓")
			v.spans = append(v.spans, tapSpan{y: v.tlY + i, from: w + 1, to: w + 2, key: "bottom"})
		}
		rows = append(rows, s)
	}
	return rows
}

// statusLine is a live line above the settings; a tap on it acts as key.
type statusLine struct {
	segs []seg
	key  string
}

func (v *chatView) statusLines(w int) []statusLine {
	var out []statusLine
	now := v.now()
	wrap := func(text, style, lead, key string, most int) {
		lines := wrapStyled(styled(text, style), w, []seg{{lead, style}}, []seg{{strings.Repeat(" ", textWidth(lead)), ""}})
		for i, l := range lines {
			if i == most {
				break
			}
			if i == most-1 && len(lines) > most {
				l = clipSegs(append(l, seg{" …", style}), w)
			}
			out = append(out, statusLine{segs: l, key: key})
		}
	}
	if v.gone {
		wrap("This chat was deleted on its device.", "31", "✗ ", "", 2)
		return out
	}
	if v.connErr != "" {
		wrap("Not connected: "+v.connErr+". Trying again.", "31", "✗ ", "", 2)
	}
	if s := v.info.Stuck; s != nil {
		text := "Same error " + strconv.Itoa(s.Count) + "×"
		if e := oneLine(s.Error); e != "" {
			text += ": " + e
		}
		key := ""
		if len(v.info.Models) > 0 {
			text += " · tap or Tab → Model to switch"
			key = "op:models"
		}
		wrap(text, "33", "⚠ ", key, 2)
	}
	if v.working() {
		frames := framesFor(v.info.Provider)
		frame := frames[int(now.Unix())%len(frames)]
		verb := workingVerb(v.info)
		if v.info.TurnStarted == 0 {
			verb = "Starting…"
		}
		stats := workingStats(v.info, now)
		ss := []seg{{frame + " ", "36"}, {verb, "36"}}
		if stats != "" {
			ss = append(ss, seg{" " + stats, "36"})
		}
		out = append(out, statusLine{segs: clipSegs(ss, w)})
		if a := workingActivity(v.info); a != "" {
			out = append(out, statusLine{segs: []seg{{"  $ ", "2"}, {fitWidth(a, w-4), "2"}}})
		}
	}
	if v.info.AgentRetry > 0 {
		why := firstNonEmptyString(v.info.AgentRetryWhy, "request failed")
		text := strings.ToUpper(why[:1]) + why[1:] + " · retry " + strconv.Itoa(v.info.AgentRetry)
		if v.info.AgentRetryMax > 0 {
			text += " of " + strconv.Itoa(v.info.AgentRetryMax)
		}
		if left := time.UnixMilli(v.info.AgentRetryAt).Sub(now); left > time.Second {
			text += " in " + elapsed(left)
		}
		if v.info.Background > 0 {
			text += " · " + helpersText(v.info) + " still running"
		}
		wrap(text, "33", "↻ ", "", 2)
	}
	if v.info.Retrying > 0 {
		text := "Retry " + strconv.Itoa(v.info.Retrying)
		if left := time.UnixMilli(v.info.RetryAt).Sub(now); left > time.Second {
			text += " in " + elapsed(left)
		}
		wrap(text+" after a service error", "33", "↻ ", "", 1)
	}
	if v.info.QuotaWait > 0 {
		text := "Every agent is at its usage limit"
		if left := time.UnixMilli(v.info.QuotaWait).Sub(now); left > time.Second {
			text += " · checks again in " + elapsed(left)
		}
		wrap(text, "33", "⏳ ", "", 2)
	}
	if v.info.Background > 0 && v.info.AgentRetry == 0 {
		wrap(helpersText(v.info)+" running", "2", "⏳ ", "", 1)
	}
	if c := v.info.Children; c != nil && c.Working+c.Waiting > 0 {
		text := countOf(c.Total, "background chat")
		if c.Working > 0 {
			text += " · " + strconv.Itoa(c.Working) + " working"
		}
		if c.Waiting > 0 {
			text += " · " + strconv.Itoa(c.Waiting) + " waiting for you"
		}
		wrap(text, "2", "⏳ ", "", 1)
	}
	if v.info.Status == agentchat.StatusError && v.info.Error != "" && !v.shownError(v.info.Error) {
		wrap(v.info.Error, "31", "✗ ", "", 2)
	}
	return out
}

func countOf(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return strconv.Itoa(n) + " " + what
}

// helpersText counts the agent's helpers (subagents) and its other background tasks.
func helpersText(i agentchat.Info) string {
	helpers := 0
	for _, t := range i.BackgroundTasks {
		if t.Kind == agentchat.TaskHelper {
			helpers++
		}
	}
	var parts []string
	if helpers > 0 {
		parts = append(parts, countOf(helpers, "helper"))
	}
	if n := i.Background - helpers; n > 0 {
		parts = append(parts, countOf(n, "background task"))
	}
	return strings.Join(parts, ", ")
}

// shownError: the timeline already says it.
func (v *chatView) shownError(msg string) bool {
	for i := len(v.items) - 1; i >= 0 && i >= len(v.items)-5; i-- {
		if v.items[i].Kind == agentchat.KindError && strings.TrimSpace(v.items[i].Text) == strings.TrimSpace(msg) {
			return true
		}
	}
	return false
}

// infoLine is the model, effort, question mode, YOLO, loop and context use; each part opens
// its menu when tapped.
func (v *chatView) infoLine(w, y int) string {
	type part struct {
		text, style, op string
		keep            int // higher stays longer
	}
	var parts []part
	if len(v.info.Models) > 0 || v.info.Model != "" || v.info.ResolvedModel != "" {
		parts = append(parts, part{v.modelName(), "", "models", 3})
	}
	if v.info.Effort != "" {
		parts = append(parts, part{v.info.Effort, "", "efforts", 1})
	}
	if mode, _ := v.interaction(); mode != "" {
		parts = append(parts, part{mode, "", "interactions", 4})
	}
	if v.yolo() {
		parts = append(parts, part{"YOLO", "1;31", "modes", 6})
	} else if v.info.Mode != "" {
		parts = append(parts, part{v.modeName(), "", "modes", 2})
	}
	if v.info.Loop {
		parts = append(parts, part{"loop", "36", "", 0})
	}
	if p := contextPercent(v.info.Usage); p >= 0 {
		style := "2"
		if p >= 80 {
			style = "33"
		}
		parts = append(parts, part{"ctx " + strconv.Itoa(p) + "%", style, "", 5})
	}
	if v.info.Stuck != nil {
		parts = append(parts, part{"stuck", "1;33", "models", 7})
	}
	width := func() int {
		n := 0
		for i, p := range parts {
			if i > 0 {
				n += 3
			}
			n += textWidth(p.text)
		}
		return n
	}
	for width() > w && len(parts) > 1 {
		// Shorten the model first, then drop the least needed part.
		over := width() - w
		model := -1
		for i, p := range parts {
			if p.op == "models" && p.text != "stuck" {
				model = i
			}
		}
		if model >= 0 && parts[model].text != v.shortModel() {
			parts[model].text = v.shortModel()
			continue
		}
		if model >= 0 && textWidth(parts[model].text)-over >= 10 {
			parts[model].text = fitWidth(parts[model].text, textWidth(parts[model].text)-over)
			break
		}
		low := 0
		for i, p := range parts {
			if p.keep < parts[low].keep {
				low = i
			}
		}
		parts = append(parts[:low], parts[low+1:]...)
	}
	var ss []seg
	x := 1
	for i, p := range parts {
		if i > 0 {
			ss = append(ss, seg{" · ", "2"})
			x += 3
		}
		ss = append(ss, seg{p.text, firstNonEmptyString(p.style, "2")})
		if p.op != "" {
			v.spans = append(v.spans, tapSpan{y: y, from: x, to: x + textWidth(p.text), key: "op:" + p.op})
		}
		x += textWidth(p.text)
	}
	return v.paint(ss, w, false)
}

// boxLines draws the message box (at most most lines, scrolled to the cursor) and where its
// cursor is within them.
func (v *chatView) boxLines(w, most int) ([]string, int, int) {
	lead := "› "
	if v.rename {
		lead = "✎ "
	}
	bw := max(w-2, 8)
	if v.comp.empty() && len(v.comp.buf) == 0 {
		ph := "Message " + agentShort(v.info.Provider) + "…"
		switch req := v.openRequest(); {
		case v.rename:
			ph = "The chat's new name"
		case req != nil && req.Request.Kind == agentchat.RequestQuestion:
			ph = "Type an answer, or a number above"
		case req != nil:
			ph = "Press a number above to answer"
		case v.working():
			ph = "Queue a message for " + agentShort(v.info.Provider) + "…"
		}
		return []string{v.paint([]seg{{lead, "1;36"}, {ph, "2"}}, w, false)}, 0, 0
	}
	lines, row, col := v.comp.layout(bw)
	from := 0
	if len(lines) > most {
		from = min(max(row-most+1, 0), len(lines)-most)
	}
	var out []string
	for i := from; i < min(from+most, len(lines)); i++ {
		l := lines[i]
		p := "  "
		if i == 0 {
			p = lead
		}
		out = append(out, v.paint([]seg{{p, "1;36"}, {string(v.comp.buf[l.from:l.to]), ""}}, w, false))
	}
	if from > 0 {
		out[0] = padTo(out[0], w) + v.sgr("2", false, "↑")
	}
	return out, row - from, col
}

type hintRow struct {
	text  string
	spans []tapSpan
}

// hintLines is the keys that fit (each can be tapped), or the last message in their place.
func (v *chatView) hintLines(w int) []hintRow {
	if v.msg != "" {
		msg := wrapWidth(v.msg, w)
		if len(msg) > 2 {
			msg = []string{msg[0], fitWidth(strings.Join(msg[1:], " "), w)}
		}
		var out []hintRow
		for _, m := range msg {
			out = append(out, hintRow{text: v.sgr("33", false, m)})
		}
		return out
	}
	type hint struct{ text, key string }
	var want []hint
	req := v.openRequest()
	switch {
	case v.menu != nil:
		want = []hint{{"↵ choose", "enter"}, {"esc back", "esc"}}
	case v.rename:
		want = []hint{{"↵ save", "enter"}, {"esc cancel", "esc"}}
	case v.sel != "" && v.isQueued(v.sel):
		want = []hint{{"↵ options", "enter"}, {"del remove", "del"}, {"esc done", "esc"}}
	case v.sel != "":
		what := "↵ expand"
		if v.isExpanded(v.sel) {
			what = "↵ collapse"
		}
		want = []hint{{what, "enter"}, {"↑↓ steps", ""}, {"esc done", "esc"}}
	case len(v.completions()) > 0:
		want = []hint{{"tab complete", "tab"}, {"↵ send", "enter"}, {"esc close", "esc"}}
	case req != nil && v.comp.empty():
		want = []hint{{"1-9 answer", ""}, {"tab menu", "tab"}, {"esc back", "esc"}}
	case v.working():
		want = []hint{{"↵ queue", "enter"}, {"esc stop", "esc"}, {"tab menu", "tab"}, {"↑ steps", "up"}}
	default:
		want = []hint{{"↵ send", "enter"}, {"tab menu", "tab"}, {"esc back", "esc"}, {"↑ steps", "up"}, {"^o details", "ctrl-o"}}
	}
	if !v.follow && v.menu == nil {
		want = append([]hint{{"end ↓", "bottom"}}, want...)
	}
	var b strings.Builder
	var spans []tapSpan
	x, used := 1, 0
	for _, h := range want {
		need := textWidth(h.text)
		if used > 0 {
			need += 3
		}
		if used+need > w {
			continue
		}
		if used > 0 {
			b.WriteString(v.sgr("2", false, " · "))
			x += 3
		}
		b.WriteString(v.sgr("2", false, h.text))
		if h.key != "" {
			spans = append(spans, tapSpan{from: x, to: x + textWidth(h.text), key: h.key})
		}
		x += textWidth(h.text)
		used += need
	}
	return []hintRow{{text: b.String(), spans: spans}}
}
