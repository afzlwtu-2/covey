//go:build !slim || agents || mcp

// Basic Markdown for the terminal chat screen: headings, bullets and numbered lists, quotes, rules, fenced code, bold, italics, inline code and links, wrapped to any width with hanging indents.
package main

import (
	"net/url"
	"strings"
	"unicode"
)

// isSafeLink reports whether raw is an http/https URL safe to render as a terminal hyperlink
// or open in a browser (no control characters, no embedded credentials).
func isSafeLink(raw string) bool {
	if raw == "" || len(raw) > 2048 {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

// linkStyle attaches an OSC-8 hyperlink target to an SGR style when href is safe.
func linkStyle(style, href string) string {
	if !isSafeLink(href) {
		return style
	}
	return style + "\x00" + href
}

// srune is one character with its SGR style.
type srune struct {
	r  rune
	st string
}

func styled(s, st string) []srune {
	out := make([]srune, 0, len(s))
	for _, r := range s {
		out = append(out, srune{r, st})
	}
	return out
}

// toSegs groups runs of one style.
func toSegs(rs []srune) []seg {
	var out []seg
	var b strings.Builder
	cur := ""
	for i, x := range rs {
		if i > 0 && x.st != cur {
			out = append(out, seg{b.String(), cur})
			b.Reset()
		}
		cur = x.st
		b.WriteRune(x.r)
	}
	if b.Len() > 0 {
		out = append(out, seg{b.String(), cur})
	}
	return out
}

// wrapStyled breaks styled text into lines of at most w cells: first goes before the first
// line and rest before the others (a hanging indent). Words break at spaces; a word longer
// than a line breaks where it must.
func wrapStyled(rs []srune, w int, first, rest []seg) [][]seg {
	var out [][]seg
	prefix := first
	start := 0
	for {
		avail := max(w-segWidth(prefix), 1)
		// Skip the spaces a break leaves at the start of a line (not the first one).
		if len(out) > 0 {
			for start < len(rs) && rs[start].r == ' ' {
				start++
			}
		}
		used, end := 0, start
		for end < len(rs) && used+runeWidth(rs[end].r) <= avail {
			used += runeWidth(rs[end].r)
			end++
		}
		if end < len(rs) {
			// Break at the last space that fits, when there is one.
			for k := end; k > start; k-- {
				if rs[k].r == ' ' {
					end = k
					break
				}
			}
			if end == start { // a character wider than the line
				end = start + 1
			}
		}
		line := append(append([]seg{}, prefix...), toSegs(rs[start:end])...)
		out = append(out, line)
		start = end
		prefix = rest
		if start >= len(rs) {
			return out
		}
		// Only spaces left: done.
		only := true
		for _, x := range rs[start:] {
			if x.r != ' ' {
				only = false
				break
			}
		}
		if only {
			return out
		}
	}
}

// hardWrap cuts text into pieces of w cells, for code and tool output (no word breaks).
func hardWrap(s string, w int) []string {
	w = max(w, 1)
	var out []string
	var b strings.Builder
	used := 0
	for _, r := range s {
		if r == '\t' {
			r = ' '
		}
		rw := runeWidth(r)
		if used+rw > w {
			out = append(out, b.String())
			b.Reset()
			used = 0
		}
		b.WriteRune(r)
		used += rw
	}
	return append(out, b.String())
}

// inline parses **bold**, __bold__, *italic*, _italic_, `code` and [text](url) in one line.
func inline(s, base string) []srune {
	add := func(st, extra string) string {
		if st == "" {
			return extra
		}
		return st + ";" + extra
	}
	rs := []rune(s)
	var out []srune
	bold, italic := false, false
	style := func() string {
		st := base
		if bold {
			st = add(st, "1")
		}
		if italic {
			st = add(st, "3")
		}
		return st
	}
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\\' && i+1 < len(rs) && unicode.IsPunct(rs[i+1]):
			i++
			out = append(out, srune{rs[i], style()})
			continue
		case r == '`':
			if j := indexRune(rs, '`', i+1); j > i {
				out = append(out, styled(string(rs[i+1:j]), add(base, "36"))...)
				i = j
				continue
			}
		case (r == '*' || r == '_') && i+1 < len(rs) && rs[i+1] == r:
			// ** or __ toggles bold when it opens before a word or closes after one.
			if bold || i+2 < len(rs) && !unicode.IsSpace(rs[i+2]) {
				if bold || hasClose(rs, i+2, r, 2) {
					bold = !bold
					i++
					continue
				}
			}
		case r == '*' || r == '_':
			// Single markers make italics at word edges only (2*3*4 and snake_case stay).
			before := i == 0 || !isWordRune(rs[i-1])
			after := i+1 >= len(rs) || !isWordRune(rs[i+1])
			if italic && i > 0 && !unicode.IsSpace(rs[i-1]) && after {
				italic = false
				continue
			}
			if !italic && before && i+1 < len(rs) && !unicode.IsSpace(rs[i+1]) && hasClose(rs, i+1, r, 1) {
				italic = true
				continue
			}
		case r == '[':
			if j := indexRune(rs, ']', i+1); j > i && j+1 < len(rs) && rs[j+1] == '(' {
				if k := indexRune(rs, ')', j+2); k > j {
					text, href := string(rs[i+1:j]), string(rs[j+2:k])
					out = append(out, styled(text, linkStyle(add(style(), "4"), href))...)
					if href != text && !strings.HasPrefix(href, "#") {
						out = append(out, styled(" ("+href+")", linkStyle(add(base, "2"), href))...)
					}
					i = k
					continue
				}
			}
		case r == 'h' && (hasPrefixRunes(rs[i:], "https://") || hasPrefixRunes(rs[i:], "http://")):
			end := i
			for end < len(rs) && !unicode.IsSpace(rs[end]) && !strings.ContainsRune("<>\"'`", rs[end]) {
				end++
			}
			for end > i && strings.ContainsRune(".,;:!?)]}", rs[end-1]) {
				if rs[end-1] == ')' && strings.Count(string(rs[i:end]), "(") >= strings.Count(string(rs[i:end]), ")") {
					break
				}
				end--
			}
			href := string(rs[i:end])
			if isSafeLink(href) {
				out = append(out, styled(href, linkStyle(add(style(), "4;36"), href))...)
				i = end - 1
				continue
			}
		}
		out = append(out, srune{r, style()})
	}
	return out
}

func hasPrefixRunes(rs []rune, prefix string) bool {
	if len(rs) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if rs[i] != rune(prefix[i]) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func indexRune(rs []rune, r rune, from int) int {
	for i := from; i < len(rs); i++ {
		if rs[i] == r {
			return i
		}
	}
	return -1
}

// hasClose: the marker (n times r) closes later on the line.
func hasClose(rs []rune, from int, r rune, n int) bool {
	for i := from; i+n <= len(rs); i++ {
		ok := true
		for k := 0; k < n; k++ {
			if rs[i+k] != r {
				ok = false
				break
			}
		}
		if ok && i > from && !unicode.IsSpace(rs[i-1]) {
			return true
		}
	}
	return false
}

// listMarker returns a list line's indent, its marker ("•" or "3.") and the text after it.
func listMarker(line string) (indent int, marker, text string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	indent = (len(line) - len(trimmed)) / 2
	if len(trimmed) >= 2 && strings.ContainsRune("-*+", rune(trimmed[0])) && trimmed[1] == ' ' {
		text = trimmed[2:]
		switch {
		case strings.HasPrefix(text, "[ ] "):
			return indent, "☐", text[4:], true
		case strings.HasPrefix(text, "[x] "), strings.HasPrefix(text, "[X] "):
			return indent, "☑", text[4:], true
		}
		return indent, "•", text, true
	}
	i := 0
	for i < len(trimmed) && i < 4 && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') && trimmed[i+1] == ' ' {
		return indent, trimmed[:i+1], trimmed[i+2:], true
	}
	return 0, "", "", false
}

// markdownLines renders Markdown as styled lines no wider than w; base styles all the text
// (dim for thoughts).
func markdownLines(text string, w int, base string) [][]seg {
	var out [][]seg
	add := func(st, extra string) string {
		if st == "" {
			return extra
		}
		return st + ";" + extra
	}
	inCode := false
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if inCode {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				inCode = false
				continue
			}
			for _, piece := range hardWrap(line, w-2) {
				out = append(out, []seg{{"│ ", add(base, "2")}, {piece, add(base, "36")}})
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			inCode = true
			fence = trimmed[:3]
			if lang := strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])); lang != "" {
				out = append(out, []seg{{fitWidth(lang, w), add(base, "2")}})
			}
			continue
		case trimmed == "":
			out = append(out, nil)
			continue
		case strings.HasPrefix(trimmed, "#"):
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			if level <= 6 && len(trimmed) > level && trimmed[level] == ' ' {
				st := add(base, "1")
				if level <= 2 {
					st = add(st, "4")
				}
				out = append(out, wrapStyled(inline(strings.TrimSpace(trimmed[level:]), st), w, nil, nil)...)
				continue
			}
		case len(trimmed) >= 3 && strings.Trim(trimmed, "-") == "" || strings.Trim(trimmed, "*") == "" && len(trimmed) >= 3 || strings.Trim(trimmed, "_") == "" && len(trimmed) >= 3:
			out = append(out, []seg{{strings.Repeat("─", max(min(w, 40), 1)), add(base, "2")}})
			continue
		case strings.HasPrefix(trimmed, ">"):
			q := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			bar := []seg{{"│ ", add(base, "2")}}
			out = append(out, wrapStyled(inline(q, add(base, "3")), w, bar, bar)...)
			continue
		case strings.HasPrefix(trimmed, "|"):
			// A table row: kept as written, cut into pieces that fit.
			if strings.Trim(trimmed, "|-: ") == "" {
				continue // the header's separator
			}
			cells := strings.Split(strings.Trim(trimmed, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			for _, piece := range hardWrap(strings.Join(cells, " │ "), w) {
				out = append(out, []seg{{piece, base}})
			}
			continue
		}
		if indent, marker, rest, ok := listMarker(line); ok {
			pad := strings.Repeat("  ", min(indent, 4))
			lead := pad + marker + " "
			out = append(out, wrapStyled(inline(rest, base), w,
				[]seg{{lead, add(base, "2")}}, []seg{{strings.Repeat(" ", textWidth(lead)), ""}})...)
			continue
		}
		out = append(out, wrapStyled(inline(trimmed, base), w, nil, nil)...)
	}
	// No blank lines at the ends, and never two in a row.
	var clean [][]seg
	for _, l := range out {
		if len(l) == 0 && (len(clean) == 0 || len(clean[len(clean)-1]) == 0) {
			continue
		}
		clean = append(clean, l)
	}
	for len(clean) > 0 && len(clean[len(clean)-1]) == 0 {
		clean = clean[:len(clean)-1]
	}
	return clean
}
