//go:build !slim || agents || mcp

// The terminal chat screen's message box: multi-line text with a cursor, wrapped to the width, moved and edited with the usual terminal keys, and the slash commands that match what is typed.
package main

import (
	"sort"
	"strings"
	"unicode"

	"covey/internal/agentchat"
)

// composer is the text being written and where the cursor is in it.
type composer struct {
	buf []rune
	cur int
}

func (c *composer) text() string { return string(c.buf) }

func (c *composer) set(s string) {
	c.buf = []rune(s)
	c.cur = len(c.buf)
}

func (c *composer) empty() bool { return strings.TrimSpace(string(c.buf)) == "" }

func (c *composer) insert(s string) {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var rs []rune
	for _, r := range s {
		if r == '\t' {
			r = ' '
		}
		if r == '\n' || !unicode.IsControl(r) {
			rs = append(rs, r)
		}
	}
	c.buf = append(c.buf[:c.cur], append(rs, c.buf[c.cur:]...)...)
	c.cur += len(rs)
}

func (c *composer) backspace() {
	if c.cur > 0 {
		c.buf = append(c.buf[:c.cur-1], c.buf[c.cur:]...)
		c.cur--
	}
}

func (c *composer) del() {
	if c.cur < len(c.buf) {
		c.buf = append(c.buf[:c.cur], c.buf[c.cur+1:]...)
	}
}

// lineStart and lineEnd are the ends of the line (between line breaks) the cursor is in.
func (c *composer) lineStart() int {
	i := c.cur
	for i > 0 && c.buf[i-1] != '\n' {
		i--
	}
	return i
}

func (c *composer) lineEnd() int {
	i := c.cur
	for i < len(c.buf) && c.buf[i] != '\n' {
		i++
	}
	return i
}

// killBefore removes the line before the cursor (Ctrl-U), or the line break when the cursor
// is at a line's start.
func (c *composer) killBefore() {
	s := c.lineStart()
	if s == c.cur && s > 0 {
		s--
	}
	c.buf = append(c.buf[:s], c.buf[c.cur:]...)
	c.cur = s
}

// killAfter removes the rest of the line (Ctrl-K).
func (c *composer) killAfter() {
	e := c.lineEnd()
	if e == c.cur && e < len(c.buf) {
		e++
	}
	c.buf = append(c.buf[:c.cur], c.buf[e:]...)
}

// killWord removes the word before the cursor (Ctrl-W).
func (c *composer) killWord() {
	i := c.cur
	for i > 0 && unicode.IsSpace(c.buf[i-1]) && c.buf[i-1] != '\n' {
		i--
	}
	for i > 0 && !unicode.IsSpace(c.buf[i-1]) {
		i--
	}
	if i == c.cur && i > 0 {
		i--
	}
	c.buf = append(c.buf[:i], c.buf[c.cur:]...)
	c.cur = i
}

// vline is one screen line of the box: buf[from:to].
type vline struct{ from, to int }

// layout wraps the text into lines of w cells and finds the cursor's line and column.
func (c *composer) layout(w int) (lines []vline, row, col int) {
	w = max(w, 1)
	start := 0
	for {
		end, used := start, 0
		for end < len(c.buf) && c.buf[end] != '\n' && used+runeWidth(c.buf[end]) <= w {
			used += runeWidth(c.buf[end])
			end++
		}
		if end == start && end < len(c.buf) && c.buf[end] != '\n' {
			end++ // a character wider than the box
		}
		if end < len(c.buf) && c.buf[end] != '\n' {
			// A full line breaks after its last space, so words stay whole.
			for k := end - 1; k > start; k-- {
				if c.buf[k] == ' ' {
					end = k + 1
					break
				}
			}
		}
		lines = append(lines, vline{start, end})
		switch {
		case end >= len(c.buf):
			goto found
		case c.buf[end] == '\n':
			start = end + 1
		default:
			start = end
		}
	}
found:
	for i, l := range lines {
		last := i == len(lines)-1
		hardEnd := l.to < len(c.buf) && c.buf[l.to] == '\n'
		if c.cur >= l.from && (c.cur < l.to || c.cur == l.to && (last || hardEnd)) {
			return lines, i, textWidth(string(c.buf[l.from:c.cur]))
		}
	}
	return lines, len(lines) - 1, 0
}

// move goes up (-1) or down (+1) a screen line, keeping the column; false at the edge.
func (c *composer) move(dir, w int) bool {
	lines, row, col := c.layout(w)
	to := row + dir
	if to < 0 || to >= len(lines) {
		return false
	}
	l := lines[to]
	i, used := l.from, 0
	for i < l.to && used+runeWidth(c.buf[i]) <= col {
		used += runeWidth(c.buf[i])
		i++
	}
	c.cur = i
	return true
}

// home and end go to the start and end of the cursor's screen line.
func (c *composer) home(w int) {
	lines, row, _ := c.layout(w)
	c.cur = lines[row].from
}

func (c *composer) end(w int) {
	lines, row, _ := c.layout(w)
	c.cur = lines[row].to
}

// localCommands are slash commands the screen handles itself, as the app does.
var localCommands = []agentchat.Command{
	{Name: "model", Description: "Choose the chat's model"},
	{Name: "effort", Description: "Choose reasoning effort"},
	{Name: "permissions", Description: "What the agent may do without asking"},
	{Name: "questions", Description: "Attended or unattended questions"},
	{Name: "mcp", Description: "List or toggle MCP servers"},
	{Name: "links", Description: "Open links from this chat"},
	{Name: "instructions", Description: "Rule files active for this chat"},
	{Name: "processes", Description: "Running background jobs"},
	{Name: "limits", Description: "Show usage limits"},
}

// slashMatches are the commands that start with what is typed ("/co" → /compact), when the
// text is a single word starting with a slash.
func slashMatches(text string, cmds []agentchat.Command) []agentchat.Command {
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \n") {
		return nil
	}
	q := strings.ToLower(text[1:])
	var out []agentchat.Command
	seen := map[string]bool{}
	for _, list := range [][]agentchat.Command{localCommands, cmds} {
		for _, c := range list {
			if seen[c.Name] || !strings.HasPrefix(strings.ToLower(c.Name), q) {
				continue
			}
			seen[c.Name] = true
			out = append(out, c)
		}
	}
	// Exact and shorter names first.
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Name) < len(out[j].Name) })
	return out
}
