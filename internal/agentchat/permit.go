// Automatic answers to an agent's permission prompts in YOLO + unattended mode (Covey chats and terminal Claude's PermissionRequest hook), refusing only removals of /, the home folder or a top-level system folder.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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
// that removes /, the home folder or a top-level folder other than /tmp; refused is that reason.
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
		for _, x := range c {
			if s, ok := x.(string); ok {
				cmd += s + " "
			}
		}
	}
	if t := DangerousRemoval(cmd, home); t != "" {
		return false, "Covey refused this automatically: it would remove " + t +
			". Remove a narrower path (a named file or a folder inside the project) instead."
	}
	return true, ""
}

var shellSplit = regexp.MustCompile(`&&|\|\||[;|&\n()]`)

// DangerousRemoval returns the target when cmd runs rm (or find … -delete) on /, the home
// folder, a top-level folder other than /tmp, or a path starting with a variable that could be
// empty ("$DIR/…" becomes "/…").
func DangerousRemoval(cmd, home string) string {
	home = strings.TrimRight(home, "/")
	for _, part := range shellSplit.Split(cmd, -1) {
		f := strings.Fields(part)
		for len(f) > 0 && (f[0] == "sudo" || f[0] == "doas" || f[0] == "command" || f[0] == "builtin" ||
			strings.Contains(f[0], "=") && !strings.HasPrefix(f[0], "-")) {
			f = f[1:]
		}
		if len(f) == 0 {
			continue
		}
		prog := filepath.Base(f[0])
		var targets []string
		switch prog {
		case "sh", "bash", "zsh", "dash", "fish":
			for i, a := range f[1:] {
				if strings.HasPrefix(a, "-") && strings.Contains(a, "c") {
					if t := DangerousRemoval(strings.Trim(strings.Join(f[i+2:], " "), `"'`), home); t != "" {
						return t
					}
					break
				}
			}
			continue
		case "rm", "rmdir", "shred":
			for _, a := range f[1:] {
				if !strings.HasPrefix(a, "-") || a == "-" {
					targets = append(targets, a)
				}
			}
		case "find":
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
			if bad := topLevel(t, home); bad != "" {
				return bad
			}
		}
	}
	return ""
}

func topLevel(t, home string) string {
	t = strings.Trim(t, `"'`)
	orig := t
	for _, h := range []string{"~", "$HOME", "${HOME}"} {
		if t == h || strings.HasPrefix(t, h+"/") {
			t = home + strings.TrimPrefix(t, h)
		}
	}
	if strings.HasPrefix(t, "$") {
		// "$DIR/x" is "/x" when DIR is empty.
		if i := strings.IndexByte(t, '/'); i > 0 {
			t = t[i:]
		} else {
			return ""
		}
	}
	if !strings.HasPrefix(t, "/") {
		return ""
	}
	clean := filepath.Clean(strings.TrimSuffix(strings.TrimSuffix(t, "*"), "/."))
	if strings.HasSuffix(t, "/*") || strings.HasSuffix(t, "/.*") {
		clean = filepath.Clean("/" + strings.TrimSuffix(strings.TrimSuffix(t, "/*"), "/.*"))
	}
	switch {
	case clean == "/":
		return "the whole filesystem (" + orig + ")"
	case home != "" && (clean == home || clean == filepath.Dir(home)):
		return "the home folder (" + orig + ")"
	case strings.Count(clean, "/") == 1 && clean != "/tmp":
		return "the top-level folder " + clean + " (" + orig + ")"
	}
	return ""
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
