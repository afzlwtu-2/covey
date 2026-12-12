// Surgical edits of agent config files: only the top-level mcpServers value of a JSON config and only the changed [mcp_servers.NAME] tables of a Codex TOML config are rewritten; every other byte stays as it was.
package mcpreg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// ---- JSON (Claude, Qwen, Gemini, Antigravity) ----

type jsonServers struct {
	has         bool
	start, end  int // the mcpServers value's span
	closeAt     int // the top-level object's closing brace
	keyIndent   string
	firstIndent string // indentation of the first top-level key, for an insert
	empty       bool   // the top-level object has no keys
	order       []string
	raw         map[string]json.RawMessage
	defs        map[string]Def
	entries     map[string]map[string]any
	unreadable  bool // mcpServers is not an object
}

func parseJSONServers(flavor string, b []byte) (jsonServers, error) {
	out := jsonServers{raw: map[string]json.RawMessage{}, defs: map[string]Def{}, entries: map[string]map[string]any{}, empty: true}
	if len(bytes.TrimSpace(b)) == 0 {
		return out, errors.New("empty config")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return out, errors.New("the config is not a JSON object")
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out, err
		}
		key, _ := t.(string)
		keyEnd := int(dec.InputOffset())
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return out, err
		}
		if out.empty {
			out.firstIndent = lineIndent(b, keyStart(b, keyEnd))
		}
		out.empty = false
		if key != "mcpServers" {
			continue
		}
		out.has = true
		out.end = int(dec.InputOffset())
		out.start = out.end - len(v)
		out.keyIndent = lineIndent(b, keyStart(b, keyEnd))
		if !bytes.Equal(bytes.TrimSpace(b[out.start:out.end]), bytes.TrimSpace(v)) {
			return out, errors.New("could not place mcpServers in the file")
		}
		if err := out.readEntries(flavor, v); err != nil {
			return out, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return out, err
	}
	out.closeAt = int(dec.InputOffset()) - 1
	if out.closeAt < 0 || b[out.closeAt] != '}' {
		return out, errors.New("could not find the end of the config")
	}
	return out, nil
}

func (j *jsonServers) readEntries(flavor string, v json.RawMessage) error {
	if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(v))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		j.unreadable = true
		return errors.New("mcpServers is not an object")
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string)
		var e json.RawMessage
		if err := dec.Decode(&e); err != nil {
			return err
		}
		if _, dup := j.raw[name]; !dup {
			j.order = append(j.order, name)
		}
		j.raw[name] = e
		var m map[string]any
		if json.Unmarshal(e, &m) == nil && m != nil {
			j.entries[name] = m
			j.defs[name] = defFrom(flavor, m)
		}
	}
	return nil
}

// keyStart walks back from just after a key's closing quote to its opening quote.
func keyStart(b []byte, keyEnd int) int {
	i := keyEnd - 2
	for i >= 0 {
		if b[i] == '"' && (i == 0 || b[i-1] != '\\') {
			return i
		}
		i--
	}
	return 0
}

// lineIndent is the whitespace before pos on its line, or "" when other text precedes it.
func lineIndent(b []byte, pos int) string {
	i := pos
	for i > 0 && (b[i-1] == ' ' || b[i-1] == '\t') {
		i--
	}
	if i > 0 && b[i-1] != '\n' {
		return ""
	}
	return string(b[i:pos])
}

// renderJSON writes want into the config: nil removes a server, a Def adds or changes it.
// Entries that stay keep their bytes; a changed one keeps the agent's own keys.
func renderJSON(flavor string, b []byte, want map[string]*Def) ([]byte, error) {
	j, err := parseJSONServers(flavor, b)
	if err != nil {
		return nil, err
	}
	pretty := j.keyIndent != "" || (!j.has && j.firstIndent != "")
	unit := "  "
	if j.has && j.keyIndent != "" {
		unit = j.keyIndent
	} else if j.firstIndent != "" {
		unit = j.firstIndent
	}
	base := unit // the mcpServers key sits one level deep
	if j.has && j.keyIndent != "" {
		base = j.keyIndent
	}
	order := append([]string(nil), j.order...)
	var added []string
	for name := range want {
		if _, ok := j.raw[name]; !ok && want[name] != nil {
			added = append(added, name)
		}
	}
	sort.Strings(added)
	order = append(order, added...)

	var items []string
	for _, name := range order {
		w, managed := want[name]
		raw, had := j.raw[name]
		var val []byte
		switch {
		case !managed:
			val = raw
		case w == nil:
			continue
		case had && j.entries[name] != nil && Same(j.defs[name], *w):
			val = raw
		default:
			m := map[string]any{}
			for k, v := range j.entries[name] {
				m[k] = v
			}
			for _, k := range managedKeys[flavor] {
				delete(m, k)
			}
			for k, v := range entryFields(flavor, *w, j.defs[name]) {
				m[k] = v
			}
			if pretty {
				val, err = json.MarshalIndent(m, base+unit, unit)
			} else {
				val, err = json.Marshal(m)
			}
			if err != nil {
				return nil, err
			}
		}
		k, _ := json.Marshal(name)
		if pretty {
			items = append(items, base+unit+string(k)+": "+string(val))
		} else {
			items = append(items, string(k)+":"+string(val))
		}
	}
	var obj string
	switch {
	case len(items) == 0:
		obj = "{}"
	case pretty:
		obj = "{\n" + strings.Join(items, ",\n") + "\n" + base + "}"
	default:
		obj = "{" + strings.Join(items, ",") + "}"
	}
	var out []byte
	if j.has {
		out = append(append(append([]byte{}, b[:j.start]...), obj...), b[j.end:]...)
	} else {
		if len(items) == 0 {
			return b, nil
		}
		// Insert before the closing brace, after the last value.
		at := j.closeAt
		for at > 0 && (b[at-1] == ' ' || b[at-1] == '\t' || b[at-1] == '\n' || b[at-1] == '\r') {
			at--
		}
		ins := `"mcpServers": ` + obj
		if pretty {
			ins = "\n" + base + ins
		}
		if !j.empty {
			ins = "," + ins
		} else if pretty {
			ins += "\n"
		}
		out = append(append(append([]byte{}, b[:at]...), ins...), b[at:]...)
	}
	// The result must still be JSON whose other keys are untouched.
	var before, after map[string]any
	if json.Unmarshal(b, &before) != nil || json.Unmarshal(out, &after) != nil {
		return nil, errors.New("the edited config would not be valid JSON")
	}
	delete(before, "mcpServers")
	delete(after, "mcpServers")
	if !reflect.DeepEqual(before, after) {
		return nil, errors.New("the edit would change more than mcpServers")
	}
	return out, nil
}

// ---- TOML (Codex) ----

func parseTOMLServers(b []byte) (map[string]Def, map[string]map[string]any, []string, error) {
	var doc map[string]any
	md, err := toml.Decode(string(b), &doc)
	if err != nil {
		return nil, nil, nil, err
	}
	defs, entries := map[string]Def{}, map[string]map[string]any{}
	var order []string
	servers, _ := doc["mcp_servers"].(map[string]any)
	for _, k := range md.Keys() {
		if len(k) == 2 && k[0] == "mcp_servers" {
			if _, ok := servers[k[1]].(map[string]any); ok {
				if _, seen := defs[k[1]]; !seen {
					order = append(order, k[1])
				}
				e := servers[k[1]].(map[string]any)
				entries[k[1]], defs[k[1]] = e, defFrom("codex", e)
			}
		}
	}
	return defs, entries, order, nil
}

// tomlHeader reads a table header line into its dotted key path.
func tomlHeader(line string) ([]string, bool) {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "[[") {
		t = strings.TrimPrefix(t, "[[")
		end := strings.Index(t, "]]")
		if end < 0 {
			return nil, false
		}
		return splitDotted(t[:end])
	}
	if !strings.HasPrefix(t, "[") {
		return nil, false
	}
	t = t[1:]
	// Find the closing bracket outside quotes.
	inQ := byte(0)
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case inQ != 0:
			if c == '\\' && inQ == '"' {
				i++
			} else if c == inQ {
				inQ = 0
			}
		case c == '"' || c == '\'':
			inQ = c
		case c == ']':
			return splitDotted(t[:i])
		}
	}
	return nil, false
}

func splitDotted(s string) ([]string, bool) {
	var out []string
	s = strings.TrimSpace(s)
	for s != "" {
		var part string
		switch s[0] {
		case '"':
			end := 1
			for end < len(s) && s[end] != '"' {
				if s[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(s) {
				return nil, false
			}
			var v string
			if json.Unmarshal([]byte(s[:end+1]), &v) != nil {
				return nil, false
			}
			part, s = v, s[end+1:]
		case '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return nil, false
			}
			part, s = s[1:end+1], s[end+2:]
		default:
			end := strings.IndexByte(s, '.')
			if end < 0 {
				end = len(s)
			}
			part, s = strings.TrimSpace(s[:end]), s[end:]
		}
		out = append(out, part)
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, ".") {
			s = strings.TrimSpace(s[1:])
		} else if s != "" {
			return nil, false
		}
	}
	return out, len(out) > 0
}

// renderTOML removes the tables of every changed or removed server and appends the new ones.
func renderTOML(b []byte, want map[string]*Def) ([]byte, error) {
	defs, entries, _, err := parseTOMLServers(b)
	if err != nil {
		return nil, err
	}
	drop := map[string]bool{}
	var write []string
	for name, w := range want {
		d, had := defs[name]
		switch {
		case w == nil && had:
			drop[name] = true
		case w != nil && (!had || !Same(d, *w)):
			drop[name] = had
			write = append(write, name)
		}
	}
	if len(drop) == 0 && len(write) == 0 {
		return b, nil
	}
	sort.Strings(write)
	// Cut the dropped servers' tables, skipping lines inside multi-line strings.
	lines := strings.SplitAfter(string(b), "\n")
	var kept strings.Builder
	cutting, inML := false, ""
	for _, l := range lines {
		if inML == "" {
			if path, ok := tomlHeader(l); ok {
				cutting = len(path) >= 2 && path[0] == "mcp_servers" && drop[path[1]]
			}
		}
		for _, q := range []string{`"""`, `'''`} {
			if inML == "" || inML == q {
				if strings.Count(l, q)%2 == 1 {
					if inML == "" {
						inML = q
					} else {
						inML = ""
					}
				}
			}
		}
		if !cutting {
			kept.WriteString(l)
		}
	}
	out := strings.TrimRight(kept.String(), "\n") + "\n"
	for _, name := range write {
		m := map[string]any{}
		for k, v := range entries[name] {
			m[k] = v
		}
		for _, k := range managedKeys["codex"] {
			delete(m, k)
		}
		for k, v := range entryFields("codex", *want[name], defs[name]) {
			m[k] = v
		}
		var buf bytes.Buffer
		enc := toml.NewEncoder(&buf)
		enc.Indent = ""
		if err := enc.Encode(map[string]any{"mcp_servers": map[string]any{name: m}}); err != nil {
			return nil, err
		}
		text := strings.TrimPrefix(buf.String(), "[mcp_servers]\n")
		text = strings.ReplaceAll(text, "\n[mcp_servers.", "\n\n[mcp_servers.")
		out += "\n" + strings.TrimRight(text, "\n") + "\n"
	}
	// Check: everything outside the changed servers decodes as before, and they read back as wanted.
	var before, after map[string]any
	if _, err := toml.Decode(string(b), &before); err != nil {
		return nil, err
	}
	if _, err := toml.Decode(out, &after); err != nil {
		return nil, fmt.Errorf("the edited Codex config would not be valid TOML: %w", err)
	}
	strip := func(doc map[string]any) map[string]any {
		s, _ := doc["mcp_servers"].(map[string]any)
		c := map[string]any{}
		for k, v := range s {
			if _, managed := want[k]; !managed {
				c[k] = v
			}
		}
		doc["mcp_servers"] = c
		return doc
	}
	newDefs, _, _, _ := parseTOMLServers([]byte(out))
	for name, w := range want {
		d, has := newDefs[name]
		if (w == nil) == has || (w != nil && !Same(d, *w)) {
			return nil, fmt.Errorf("the edited Codex config does not read back %s as wanted", name)
		}
	}
	if !reflect.DeepEqual(strip(before), strip(after)) {
		return nil, errors.New("the edit would change more of the Codex config than its MCP servers")
	}
	return []byte(out), nil
}
