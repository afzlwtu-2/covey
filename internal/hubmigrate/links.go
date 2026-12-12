// Each agent's user rules file pointed at the hub's AGENTS.md: the check, the repair, and the agents it knows.
package hubmigrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// linkPlaces lists where each installed agent reads its user rules.
func linkPlaces(home string) []Link {
	var out []Link
	dir := func(rel string) bool {
		st, err := os.Stat(filepath.Join(home, rel))
		return err == nil && st.IsDir()
	}
	add := func(agent, kind, rel string) {
		out = append(out, Link{Agent: agent, Kind: kind, Path: filepath.Join(home, rel)})
	}
	if dir(".claude") {
		add("Claude Code", "import", ".claude/CLAUDE.md")
	}
	if dir(".codex") {
		add("Codex", "symlink", ".codex/AGENTS.md")
	}
	// Extra Codex homes (CODEX_HOME=~/.codex-<name>) and aisw profiles.
	if matches, _ := filepath.Glob(filepath.Join(home, ".codex-*", "config.toml")); len(matches) > 0 {
		for _, m := range matches {
			rel, _ := filepath.Rel(home, filepath.Join(filepath.Dir(m), "AGENTS.md"))
			add("Codex ("+filepath.Base(filepath.Dir(m))+")", "symlink", rel)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(home, ".aisw", "profiles", "codex", "*")); len(matches) > 0 {
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && st.IsDir() {
				rel, _ := filepath.Rel(home, filepath.Join(m, "AGENTS.md"))
				add("Codex (aisw "+filepath.Base(m)+")", "symlink", rel)
			}
		}
	}
	if dir(".qwen") {
		add("Qwen Code", "symlink", ".qwen/QWEN.md")
	}
	if dir(".gemini") {
		add("Gemini CLI and Antigravity", "symlink", ".gemini/GEMINI.md")
		// Antigravity also reads AGENTS.md; only an existing one is kept in line.
		if _, err := os.Lstat(filepath.Join(home, ".gemini", "AGENTS.md")); err == nil {
			add("Antigravity", "symlink", ".gemini/AGENTS.md")
		}
	}
	if dir(".config/opencode") {
		add("opencode", "symlink", ".config/opencode/AGENTS.md")
	}
	return out
}

// CheckLinks says, for each installed agent, whether its rules file reaches the hub's AGENTS.md.
func CheckLinks(o Options) []Link {
	want := filepath.Join(o.hub(), "AGENTS.md")
	wantReal, wantErr := filepath.EvalSymlinks(want)
	old := filepath.Join(o.Home, oldRules)
	oldText, _ := os.ReadFile(old)
	hubText, _ := os.ReadFile(want)
	importLine := "@" + tilde(o.Home, want)
	out := []Link{}
	for _, l := range linkPlaces(o.Home) {
		if l.Kind == "symlink" {
			l.Want, _ = filepath.Rel(filepath.Dir(l.Path), want)
		} else {
			l.Want = importLine
		}
		if l.Kind == "symlink" && strings.HasSuffix(l.Path, string(filepath.Separator)+"AGENTS.md") {
			if _, err := os.Lstat(filepath.Join(filepath.Dir(l.Path), "AGENTS.override.md")); err == nil {
				l.State, l.Now = "custom", "AGENTS.override.md takes precedence"
				out = append(out, l)
				continue
			}
		}
		st, err := os.Lstat(l.Path)
		switch {
		case err != nil:
			l.State = "missing"
		case st.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(l.Path)
			l.Now = target
			abs := target
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(filepath.Dir(l.Path), target)
			}
			abs = filepath.Clean(abs)
			real, rerr := filepath.EvalSymlinks(l.Path)
			switch {
			case wantErr == nil && rerr == nil && real == wantReal:
				l.State = "ok"
			case abs == old:
				l.State = "old"
			case rerr != nil:
				l.State = "broken"
			default:
				l.State = "custom"
			}
		case !st.Mode().IsRegular():
			l.State = "conflict"
		default:
			b, _ := os.ReadFile(l.Path)
			switch {
			case l.Kind == "import" && hasLine(b, importLine):
				l.State = "ok"
			case l.Kind == "import" && bytes.Contains(b, []byte("~/"+oldRules)):
				l.State, l.Now = "old", "names ~/AGENTS.md"
			case l.Kind == "import":
				l.State, l.Now = "missing", "no import of the hub's AGENTS.md"
			case len(b) > 0 && (bytes.Equal(b, oldText) || bytes.Equal(b, hubText)):
				l.State, l.Now = "old", "a copy of the rules"
			default:
				l.State, l.Now = "custom", "the agent's own rules file"
			}
		}
		out = append(out, l)
	}
	return out
}

func hasLine(b []byte, line string) bool {
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}

// claudeSentence is the old pointer's claim that Claude Code finds ~/AGENTS.md by itself,
// which is no longer true once the rules live in the hub.
const claudeSentence = " Claude Code loads it on its own for any directory under `~`."

// fixLink points one link at the hub's AGENTS.md.
func fixLink(o Options, l Link) error {
	want := filepath.Join(o.hub(), "AGENTS.md")
	if _, err := os.Stat(want); err != nil {
		return fmt.Errorf("the hub has no AGENTS.md yet: %w", err)
	}
	st, err := os.Lstat(l.Path)
	exists := err == nil
	if l.Kind == "symlink" || (exists && st.Mode()&os.ModeSymlink != 0) {
		rel, err := filepath.Rel(filepath.Dir(l.Path), want)
		if err != nil {
			return err
		}
		tmp := l.Path + ".covey-link"
		_ = os.Remove(tmp)
		if err := os.Symlink(rel, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, l.Path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		return nil
	}
	// Claude Code's CLAUDE.md: an import line first, and the old path named nowhere.
	importLine := "@" + tilde(o.Home, want)
	var text string
	if exists {
		b, err := os.ReadFile(l.Path)
		if err != nil {
			return err
		}
		text = string(b)
	}
	if hasLine([]byte(text), importLine) {
		return nil
	}
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "@~/"+oldRules {
			continue
		}
		kept = append(kept, line)
	}
	body := strings.TrimSpace(strings.ReplaceAll(strings.Join(kept, "\n"), claudeSentence, ""))
	body = strings.ReplaceAll(body, "~/"+oldRules, tilde(o.Home, want))
	out := importLine + "\n"
	if body != "" {
		out += "\n" + body + "\n"
	}
	mode := os.FileMode(0o644)
	if exists {
		mode = st.Mode().Perm()
	}
	return writeAtomic(l.Path, []byte(out), mode)
}

// RepairLinks fixes every link that is missing, old or broken; the agent's own rules files
// and anything Covey cannot read stay as they are. Each change is saved first, so the
// previous links can be put back by hand from the hub's .rollback folder.
func RepairLinks(o Options) ([]Link, error) {
	if _, err := os.Stat(filepath.Join(o.hub(), "AGENTS.md")); err != nil {
		return CheckLinks(o), errors.New("the hub has no AGENTS.md yet; migrate first")
	}
	var saved []savedLink
	var todo []Link
	for _, l := range CheckLinks(o) {
		if l.State == "missing" || l.State == "old" || l.State == "broken" {
			saved = append(saved, saveLink(l.Path))
			todo = append(todo, l)
		}
	}
	if len(todo) > 0 {
		if err := os.MkdirAll(rollbackRoot(o.hub()), 0o700); err != nil {
			return nil, err
		}
		b, _ := json.MarshalIndent(saved, "", " ")
		name := filepath.Join(rollbackRoot(o.hub()), "links-"+newID(o.now())+".json")
		if err := writeAtomic(name, b, 0o600); err != nil {
			return nil, err
		}
	}
	for _, l := range todo {
		if err := fixLink(o, l); err != nil {
			return CheckLinks(o), err
		}
	}
	return CheckLinks(o), nil
}

// State is the cheap migration status: no file is read beyond the links.
type State struct {
	Migrated  bool       `json:"migrated"`
	Hub       string     `json:"hub"`
	OldPaths  []string   `json:"old_paths,omitempty"`
	Links     []Link     `json:"links"`
	Rollbacks []Rollback `json:"rollbacks,omitempty"`
}

// Status says whether the rules live in the hub, which old paths still hold real files, and
// how each agent's rules link stands.
func Status(o Options) State {
	st := State{Hub: o.hub(), Links: CheckLinks(o), Rollbacks: rollbacks(o.hub())}
	if fi, err := os.Stat(filepath.Join(o.hub(), "AGENTS.md")); err == nil && fi.Mode().IsRegular() {
		st.Migrated = true
	}
	for _, name := range []string{oldRules, oldDocs, oldSessions} {
		if fi, err := os.Lstat(filepath.Join(o.Home, name)); err == nil && fi.Mode()&os.ModeSymlink == 0 {
			if name == oldDocs && onlyLinks(filepath.Join(o.Home, name)) {
				continue // the compatibility folder
			}
			st.OldPaths = append(st.OldPaths, filepath.Join(o.Home, name))
		}
	}
	return st
}

func onlyLinks(dir string) bool {
	only := true
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Type()&os.ModeSymlink == 0 {
			only = false
		}
		return nil
	})
	return only
}
