// Instruction files per chat: which AGENTS.md, CLAUDE.md, GEMINI.md or QWEN.md files the chat's agent reads for its folder (by each agent's own lookup rules) and their text, for the chat's Context sheet.
package agentchat

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// InstructionFile is one instruction file the chat's agent reads.
type InstructionFile struct {
	Path string `json:"path"`
	// Scope: user (the agent's global file), project (the folder or one above it), import
	// (pulled in by an @path line of another file).
	Scope     string `json:"scope"`
	Size      int64  `json:"size"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Instructions are a chat's instruction files, in the order the agent reads them.
type Instructions struct {
	Files []InstructionFile `json:"files"`
	Note  string            `json:"note,omitempty"`
}

// instructionText caps the text sent per file.
const instructionText = 64 << 10

// instructionRules says where an agent looks: its user files, the names it reads in the folder
// and each folder above it, and whether it stops at the repository root.
type instructionRules struct {
	user    []string // relative to HOME
	names   []string // per folder, first match wins when first is set
	first   bool
	gitStop bool // walk up only to the repository root (else to /)
	imports bool // @path lines pull in more files (Claude)
	note    string
}

func rulesFor(p Provider) instructionRules {
	switch {
	case p.Protocol == ProtoClaude || p.ID == "claude-acp":
		return instructionRules{user: []string{".claude/CLAUDE.md"}, names: []string{"CLAUDE.md", ".claude/CLAUDE.md", "CLAUDE.local.md", "AGENTS.md"},
			imports: true, note: "Claude Code reads CLAUDE.md and AGENTS.md in this folder and every folder above it, your ~/.claude/CLAUDE.md, and files those name with @path."}
	case p.Protocol == ProtoCodex:
		return instructionRules{user: []string{".codex/AGENTS.override.md", ".codex/AGENTS.md"}, names: []string{"AGENTS.override.md", "AGENTS.md"},
			first: true, gitStop: true, note: "Codex reads ~/.codex/AGENTS.md and AGENTS.md (or AGENTS.override.md) from the repository root down to this folder."}
	case p.ID == "gemini":
		return instructionRules{user: []string{".gemini/GEMINI.md"}, names: []string{"GEMINI.md"}, gitStop: true,
			note: "Gemini CLI reads ~/.gemini/GEMINI.md and GEMINI.md from the repository root down to this folder."}
	case p.ID == "qwen":
		return instructionRules{user: []string{".qwen/QWEN.md"}, names: []string{"QWEN.md"}, gitStop: true,
			note: "Qwen Code reads ~/.qwen/QWEN.md and QWEN.md from the repository root down to this folder."}
	case p.ID == "agy":
		return instructionRules{user: []string{".gemini/GEMINI.md"}, names: []string{"GEMINI.md", "AGENTS.md"}, gitStop: true,
			note: "Antigravity reads GEMINI.md and AGENTS.md like Gemini CLI: ~/.gemini/GEMINI.md and the repository root down to this folder."}
	default:
		return instructionRules{user: []string{".config/opencode/AGENTS.md"}, names: []string{"AGENTS.md"}, gitStop: true,
			note: p.Name + ": AGENTS.md from the repository root down to this folder (the common convention)."}
	}
}

// Instructions lists the instruction files the chat's agent reads for its folder.
func (m *Manager) Instructions(id string) (Instructions, error) {
	s, err := m.Get(id)
	if err != nil {
		return Instructions{}, err
	}
	info := s.Info()
	p, err := m.provider(info.Provider)
	if err != nil {
		return Instructions{}, err
	}
	home := envValue(m.Launcher.environ(), "HOME")
	return findInstructions(rulesFor(p), home, info.Cwd), nil
}

func findInstructions(r instructionRules, home, cwd string) Instructions {
	out := Instructions{Note: r.note, Files: []InstructionFile{}}
	seen := map[string]bool{}
	add := func(path, scope string) bool {
		path = filepath.Clean(path)
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return false
		}
		if seen[real] {
			return true
		}
		st, err := os.Stat(real)
		if err != nil || !st.Mode().IsRegular() {
			return false
		}
		seen[real] = true
		f := InstructionFile{Path: path, Scope: scope, Size: st.Size()}
		if b, err := readHead(real, instructionText); err == nil {
			f.Text, f.Truncated = string(b), st.Size() > instructionText
		}
		out.Files = append(out.Files, f)
		if r.imports {
			for _, imp := range importsOf(f.Text, filepath.Dir(path), home) {
				if len(out.Files) < 40 {
					addImport(&out, imp, seen, home)
				}
			}
		}
		return true
	}
	if home != "" {
		for _, u := range r.user {
			if add(filepath.Join(home, u), "user") && r.first {
				break
			}
		}
	}
	// From the top folder down to the chat's folder.
	var dirs []string
	for d := filepath.Clean(cwd); ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if r.gitStop && exists(filepath.Join(d, ".git")) {
			break
		}
		if d == filepath.Dir(d) {
			if r.gitStop {
				dirs = dirs[:1] // not in a repository: the folder itself only
			}
			break
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		for _, n := range r.names {
			if add(filepath.Join(dirs[i], n), "project") && r.first {
				break
			}
		}
	}
	return out
}

// addImport adds a file named by an @path line (Claude's memory imports), one level deep at a
// time through add's own recursion.
func addImport(out *Instructions, path string, seen map[string]bool, home string) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || seen[real] {
		return
	}
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	seen[real] = true
	f := InstructionFile{Path: path, Scope: "import", Size: st.Size()}
	if b, err := readHead(real, instructionText); err == nil {
		f.Text, f.Truncated = string(b), st.Size() > instructionText
	}
	out.Files = append(out.Files, f)
	for _, imp := range importsOf(f.Text, filepath.Dir(path), home) {
		if len(out.Files) < 40 {
			addImport(out, imp, seen, home)
		}
	}
}

var codeSpanRE = regexp.MustCompile("`[^`]*`")

var importRE = regexp.MustCompile(`(?m)(?:^|\s)@((?:~/|/|\./|\.\./)?[A-Za-z0-9_.\-/]+\.[A-Za-z0-9]+)`)

// importsOf finds @path imports outside code spans and fences.
func importsOf(text, dir, home string) []string {
	var out []string
	fence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		line = codeSpanRE.ReplaceAllString(line, "")
		for _, mm := range importRE.FindAllStringSubmatch(line, -1) {
			p := mm[1]
			switch {
			case strings.HasPrefix(p, "~/"):
				if home == "" {
					continue
				}
				p = filepath.Join(home, p[2:])
			case !filepath.IsAbs(p):
				p = filepath.Join(dir, p)
			}
			out = append(out, p)
		}
	}
	return out
}

func readHead(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	k, err := f.Read(buf)
	if k > 0 {
		return buf[:k], nil
	}
	return nil, err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
