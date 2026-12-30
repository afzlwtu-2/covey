// Automatic answers to an agent's permission prompts in YOLO mode (Covey chats), refusing only removals of /, the home folder or a top-level system folder, and following the variables a command sets.
package agentchat

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ReadInteractionMode is the device's interaction mode: the Covey chat settings' override, else
// ~/.agent-mode; missing or invalid means unattended, like the terminal workflow.
func ReadInteractionMode(state, home string) string {
	if raw, err := os.ReadFile(filepath.Join(state, "agentchat", "settings.json")); err == nil {
		var s Settings
		if json.Unmarshal(raw, &s) == nil && (s.Interaction == ModeAttended || s.Interaction == ModeUnattended) {
			return s.Interaction
		}
	}
	if b, err := os.ReadFile(filepath.Join(home, ".agent-mode")); err == nil {
		if v := strings.TrimSpace(string(b)); v == ModeAttended || v == ModeUnattended {
			return v
		}
	}
	return ModeUnattended
}

// AutoPermit decides a permission prompt that an agent in YOLO mode raised anyway (Claude Code's
// safety checks ask even under bypassPermissions: protected files such as .git, shell profiles
// and Claude's settings, and removals of top-level paths). It allows everything except a command
// that removes /, the home folder or a top-level folder other than /tmp, or one that would if a
// variable Covey cannot resolve were empty; refused is that reason.
func AutoPermit(tool string, input json.RawMessage, home string) (allow bool, refused string) {
	if tool != "Bash" && tool != "exec" && tool != "shell" {
		return true, ""
	}
	var in struct {
		Command any `json:"command"`
	}
	_ = json.Unmarshal(input, &in)
	cmd := ""
	switch c := in.Command.(type) {
	case string:
		cmd = c
	case []any:
		var argv []string
		for _, x := range c {
			if s, ok := x.(string); ok {
				argv = append(argv, s)
			}
		}
		if len(argv) == 3 && isShell(argv[0]) && shellScriptFlag(argv[1]) {
			argv = argv[2:] // the script itself, so its variables are followed
		}
		cmd = strings.Join(argv, " ")
	}
	target, unknown := removalRisk(cmd, home)
	switch {
	case unknown != "":
		return false, "Covey refused this automatically: it cannot tell what $" + unknown + " is in " + target +
			". Write the full path, or use ${" + unknown + ":?}, which stops the command when it is empty."
	case target != "":
		return false, "Covey refused this automatically: it would remove " + target +
			". Remove a narrower path (a named file or a folder inside the project) instead."
	}
	return true, ""
}

func isShell(prog string) bool {
	switch filepath.Base(prog) {
	case "sh", "bash", "zsh", "dash", "fish":
		return true
	}
	return false
}

func shellScriptFlag(a string) bool {
	return strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c")
}

var (
	shellSplit  = regexp.MustCompile(`&&|\|\||[;|&\n()]`)
	shellAssign = regexp.MustCompile(`^([A-Za-z_]\w*)(\+?)=(.*)$`)
	// shellVarStart is the variable a word starts with, in any form.
	shellVarStart = regexp.MustCompile(`^\$\{?(\w+)`)
	// shellVar matches $NAME, ${NAME} and ${NAME:?message}.
	shellVar = regexp.MustCompile(`\$(?:([A-Za-z_]\w*)|\{([A-Za-z_]\w*)(:\?[^}]*)?\})`)
	// singleQuotedScript is a whole command that only runs a script given in single quotes.
	singleQuotedScript = regexp.MustCompile(`^\s*(\S+)\s+(-\w+)\s+'([^']*)'\s*$`)
)

// DangerousRemoval returns the target when cmd runs rm (or find … -delete) on /, the home
// folder, a top-level folder other than /tmp, or a path starting with a variable that could be
// empty ("$DIR/…" becomes "/…").
func DangerousRemoval(cmd, home string) string {
	target, _ := removalRisk(cmd, home)
	return target
}

// shellVars are the variables a command has certainly set so far, by name; a name it may have
// changed in a way Covey does not follow is absent.
type shellVars map[string]string

// expand replaces the variables in word whose values are known. A ${NAME:?} that is not known
// stops the command when it is empty, so it counts as an ordinary name.
func (v shellVars) expand(word string) string {
	return shellVar.ReplaceAllStringFunc(word, func(ref string) string {
		m := shellVar.FindStringSubmatch(ref)
		name := m[1] + m[2]
		if val, ok := v[name]; ok && (val != "" || m[3] == "") {
			return val
		}
		if m[3] != "" {
			return name
		}
		return ref
	})
}

// set records NAME=value; a value Covey cannot work out forgets the name.
func (v shellVars) set(name, value string, certain bool) {
	delete(v, name)
	if !certain {
		return
	}
	if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
		if value[0] == '\'' && strings.Contains(value, "$") {
			return
		}
		value = value[1 : n-1]
	}
	if value = v.expand(value); !strings.ContainsAny(value, "$`\"'\\") {
		v[name] = value
	}
}

// loop records the variable of "for name in words…": the word nearest to a top-level path, as
// each is used in turn. Words made by an expansion are never empty, unlike an unset variable.
func (v shellVars) loop(name string, words []string, home string) {
	delete(v, name)
	if len(words) < 2 || words[0] != "in" {
		return
	}
	pick, best := "", 0
	for _, w := range words[1:] {
		w = v.expand(strings.Trim(w, `'`))
		if strings.ContainsAny(w, "$`") {
			if strings.HasPrefix(w, `"`) {
				return // a quoted expansion can be empty
			}
			w = name
		}
		w = strings.Trim(w, `"`)
		depth := 1000
		if bad, _ := topLevel(w, home, v); bad != "" {
			depth = 1
		} else if strings.HasPrefix(w, "/") {
			depth = strings.Count(filepath.Clean(w), "/")
		}
		if pick == "" || depth < best {
			pick, best = w, depth
		}
	}
	v[name] = pick
}

// removalRisk is DangerousRemoval; unknown names the variable that decides whether the target is
// one, when Covey cannot tell its value. It follows plain assignments made earlier in cmd.
func removalRisk(cmd, home string) (target, unknown string) {
	home = strings.TrimRight(home, "/")
	if m := singleQuotedScript.FindStringSubmatch(cmd); m != nil && isShell(m[1]) && shellScriptFlag(m[2]) {
		cmd = m[3]
	}
	vars := shellVars{"HOME": home}
	// What a block or subshell changed is uncertain after it: it may not have run.
	type block struct {
		paren  bool
		before shellVars
	}
	var blocks []block
	var chained []string
	leave := func() {
		before := blocks[len(blocks)-1].before
		for name, val := range before {
			if now, ok := vars[name]; !ok || now != val {
				delete(before, name)
			}
		}
		vars = before
		blocks = blocks[:len(blocks)-1]
	}
	quoted, heredoc := quotedParts(cmd), strings.Index(strings.ReplaceAll(cmd, "<<<", "   "), "<<")
	seps := append(shellSplit.FindAllStringIndex(cmd, -1), []int{len(cmd), len(cmd)})
	start, sep := 0, ""
	for _, at := range seps {
		part, from, prev, next := cmd[start:at[0]], start, sep, cmd[at[0]:at[1]]
		start, sep = at[1], next
		switch prev {
		case "(":
			blocks = append(blocks, block{true, maps.Clone(vars)})
		case ")":
			// In "case" a pattern ends with ")" and opens nothing.
			if n := len(blocks); n > 0 && blocks[n-1].paren {
				leave()
			}
		}
		// After "x && D=…" only the rest of that chain is sure of D.
		if prev != "&&" {
			for _, name := range chained {
				delete(vars, name)
			}
			chained = nil
		}
		// Text in quotes or a heredoc sets nothing, a pipe's or background command's variables
		// stay there, and one after || may never be set.
		certain := !quoted[from] && (heredoc < 0 || from < heredoc) &&
			(prev == "" || prev == ";" || prev == "&&" || prev == "\n" || prev == "(" || prev == ")") &&
			(next == "" || next == ";" || next == "\n" || next == "&&" || next == ")")
		f := strings.Fields(part)
		if i := slices.IndexFunc(f, func(w string) bool { return strings.HasPrefix(w, "#") }); i >= 0 {
			f = f[:i]
		}
	keywords:
		for ; len(f) > 0; f = f[1:] {
			switch f[0] {
			case "if", "while", "until", "for", "select", "case", "{":
				blocks = append(blocks, block{false, maps.Clone(vars)})
				if (f[0] == "for" || f[0] == "select") && len(f) > 1 {
					vars.loop(f[1], f[2:], home)
				}
			case "fi", "done", "esac", "}", "else", "elif":
				if len(blocks) > 0 {
					leave()
				}
				if f[0] == "else" || f[0] == "elif" {
					blocks = append(blocks, block{false, maps.Clone(vars)})
				}
			case "do", "then", "!", "time":
			default:
				break keywords
			}
		}
		if len(f) > 0 {
			switch f[0] {
			case "export", "readonly", "local", "declare", "typeset":
				i := 1
				for i < len(f) && strings.HasPrefix(f[i], "-") {
					i++
				}
				if i < len(f) && shellAssign.MatchString(f[i]) {
					f = f[i:]
				}
			case "read", "unset", "mapfile", "readarray", "getopts", "printf", "let":
				for _, a := range f[1:] {
					delete(vars, a)
				}
			case "eval", "source", ".":
				clear(vars)
			}
		}
		onlySets := len(f) > 0
		for _, a := range f {
			onlySets = onlySets && shellAssign.MatchString(a)
		}
		for len(f) > 0 && (f[0] == "sudo" || f[0] == "doas" || f[0] == "command" || f[0] == "builtin" ||
			strings.Contains(f[0], "=") && !strings.HasPrefix(f[0], "-")) {
			// "X=1 rm $X" expands the X from before, so only assignments on their own count.
			if m := shellAssign.FindStringSubmatch(f[0]); m != nil {
				vars.set(m[1], m[3], certain && onlySets && m[2] == "")
				if prev == "&&" {
					chained = append(chained, m[1])
				}
			}
			f = f[1:]
		}
		if len(f) == 0 {
			continue
		}
		var targets []string
		switch prog := filepath.Base(f[0]); {
		case isShell(prog):
			for i, a := range f[1:] {
				if shellScriptFlag(a) {
					if t, u := removalRisk(strings.Trim(strings.Join(f[i+2:], " "), `"'`), home); t != "" {
						return t, u
					}
					break
				}
			}
			continue
		case prog == "rm" || prog == "rmdir" || prog == "shred":
			for _, a := range f[1:] {
				if !strings.HasPrefix(a, "-") || a == "-" {
					targets = append(targets, a)
				}
			}
		case prog == "find":
			if strings.Contains(part, "-delete") || strings.Contains(part, "-exec rm") {
				for _, a := range f[1:] {
					if strings.HasPrefix(a, "-") {
						break
					}
					targets = append(targets, a)
				}
			}
		default:
			continue
		}
		for _, t := range targets {
			if bad, name := topLevel(t, home, vars); bad != "" {
				return bad, name
			}
		}
	}
	return "", ""
}

// quotedParts reports, for each offset in cmd, whether it is inside quotes.
func quotedParts(cmd string) []bool {
	in := make([]bool, len(cmd)+1)
	var quote byte
	for i := 0; i < len(cmd); i++ {
		in[i] = quote != 0
		switch c := cmd[i]; {
		case c == '\\' && quote != '\'' && i+1 < len(cmd):
			i++
			in[i] = quote != 0
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		}
	}
	in[len(cmd)] = quote != 0
	return in
}

// topLevel describes t when removing it would take a whole top-level folder; unknown is the
// variable t starts with when only its value decides that.
func topLevel(t, home string, vars shellVars) (bad, unknown string) {
	t = strings.Trim(t, `"'`)
	orig := t
	t = vars.expand(strings.ReplaceAll(t, `"`, "")) // "$DIR"/x
	if t == "~" || strings.HasPrefix(t, "~/") {
		t = home + t[1:]
	}
	if strings.HasPrefix(t, "$") {
		// "$DIR/x" is "/x" when DIR is empty.
		i := strings.IndexByte(t, '/')
		if i < 0 {
			return "", ""
		}
		if m := shellVarStart.FindStringSubmatch(t); m != nil {
			unknown = m[1]
		}
		t = t[i:]
	}
	if !strings.HasPrefix(t, "/") {
		return "", ""
	}
	clean := filepath.Clean(strings.TrimSuffix(strings.TrimSuffix(t, "*"), "/."))
	if strings.HasSuffix(t, "/*") || strings.HasSuffix(t, "/.*") {
		clean = filepath.Clean("/" + strings.TrimSuffix(strings.TrimSuffix(t, "/*"), "/.*"))
	}
	switch {
	case clean == "/":
		bad = "the whole filesystem (" + orig + ")"
	case home != "" && (clean == home || clean == filepath.Dir(home)):
		bad = "the home folder (" + orig + ")"
	case strings.Count(clean, "/") == 1 && clean != "/tmp":
		bad = "the top-level folder " + clean + " (" + orig + ")"
	default:
		return "", ""
	}
	if unknown != "" {
		return orig, unknown
	}
	return bad, ""
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
