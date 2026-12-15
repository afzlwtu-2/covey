// Parses .gitignore files recursively across a project and its subdirectories while protecting env and credential files from accidental exclusion.
package agentchat

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type gitignoreRule struct {
	baseDir  string // "" for root, else slash-separated relative dir like "app/android"
	pattern  string // cleaned pattern without leading/trailing slash or leading '!'
	negated  bool
	dirOnly  bool
	anchored bool // true if pattern had leading '/' or contained '/' (excluding trailing '/')
}

// projectGitignore holds scoped .gitignore rules collected from a project root and its subdirectories.
type projectGitignore struct {
	rules []gitignoreRule
	files []string // relative paths of loaded .gitignore files
}

// loadProjectGitignore scans root (and nested subdirectories up to depth 5, skipping .git and
// giant already-ignored directories) for .gitignore files plus .git/info/exclude.
func loadProjectGitignore(root string) *projectGitignore {
	gi := &projectGitignore{}
	if b, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude")); err == nil {
		gi.addContent("", string(b))
	}
	var walk func(rel string, depth int)
	visited := 0
	walk = func(rel string, depth int) {
		if depth > 5 || visited >= 3000 {
			return
		}
		visited++
		cur := root
		if rel != "" {
			cur = filepath.Join(root, filepath.FromSlash(rel))
		}
		if b, err := os.ReadFile(filepath.Join(cur, ".gitignore")); err == nil {
			gi.addContent(rel, string(b))
			gi.files = append(gi.files, joinRel(rel, ".gitignore"))
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := e.Name()
			if name == ".git" || name == ".covey-borrowed" || name == "node_modules" {
				continue
			}
			childRel := joinRel(rel, name)
			// Skip recursing into directories already ignored by parent .gitignore rules.
			if gi.Matches(childRel, true) {
				continue
			}
			if omitProjectEntry(name, true) {
				continue
			}
			walk(childRel, depth+1)
		}
	}
	walk("", 0)
	return gi
}

func (g *projectGitignore) addContent(baseDir, content string) {
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " \t\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Unescape leading \# or \!
		if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		r := gitignoreRule{baseDir: baseDir}
		if strings.HasPrefix(line, "!") {
			r.negated = true
			line = line[1:]
		}
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			r.anchored = true
		}
		r.pattern = line
		g.rules = append(g.rules, r)
	}
}

// Matches reports whether slash-separated relative path rel is ignored by any loaded .gitignore rule.
// Protected env and credential files (e.g. .env, key.properties, *.jks) are never ignored here
// so offline borrows retain required runtime configuration and release signing files.
func (g *projectGitignore) Matches(rel string, isDir bool) bool {
	if g == nil || len(g.rules) == 0 {
		return false
	}
	rel = path.Clean(strings.TrimPrefix(filepath.ToSlash(rel), "/"))
	if rel == "" || rel == "." {
		return false
	}
	if !isDir && isProtectedEnvOrCredentialPath(rel) {
		return false
	}
	ignored := false
	for _, r := range g.rules {
		var sub string
		if r.baseDir == "" {
			sub = rel
		} else if strings.HasPrefix(rel, r.baseDir+"/") {
			sub = strings.TrimPrefix(rel, r.baseDir+"/")
		} else {
			continue
		}
		if r.matches(sub, isDir) {
			ignored = !r.negated
		}
	}
	return ignored
}

func (r gitignoreRule) matches(sub string, isDir bool) bool {
	if r.dirOnly && !isDir {
		// Also match files inside an ignored directory when checking full paths.
		parts := strings.Split(sub, "/")
		for i := 0; i < len(parts)-1; i++ {
			anc := strings.Join(parts[:i+1], "/")
			if r.matchTarget(anc) {
				return true
			}
		}
		return false
	}
	return r.matchTarget(sub)
}

func (r gitignoreRule) matchTarget(sub string) bool {
	if r.anchored {
		return globMatch(r.pattern, sub)
	}
	// Unanchored pattern matches the basename or any path segment (or sub-path with **).
	if strings.Contains(r.pattern, "**") {
		return globMatch(r.pattern, sub)
	}
	if globMatch(r.pattern, path.Base(sub)) {
		return true
	}
	return globMatch(r.pattern, sub)
}

// globMatch matches slash-separated paths supporting '*', '?', '[...]', and '**' across segments.
func globMatch(pattern, target string) bool {
	if !strings.Contains(pattern, "**") {
		ok, err := path.Match(pattern, target)
		return err == nil && ok
	}
	pSegs := strings.Split(pattern, "/")
	tSegs := strings.Split(target, "/")
	return matchSegs(pSegs, tSegs)
}

func matchSegs(p, t []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			// Skip consecutive **
			for len(p) > 1 && p[1] == "**" {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for i := 0; i <= len(t); i++ {
				if matchSegs(p[1:], t[i:]) {
					return true
				}
			}
			return false
		}
		if len(t) == 0 {
			return false
		}
		ok, err := path.Match(p[0], t[0])
		if err != nil || !ok {
			return false
		}
		p, t = p[1:], t[1:]
	}
	return len(t) == 0
}

// isProtectedEnvOrCredentialPath returns true for project env, signing, SDK config, and
// credential files that are commonly listed in .gitignore but must still be carried when
// borrowing a folder for offline work.
func isProtectedEnvOrCredentialPath(rel string) bool {
	lower := strings.ToLower(path.Base(rel))
	switch {
	case lower == ".env" || strings.HasPrefix(lower, ".env."):
		return true
	case lower == "key.properties" || lower == "local.properties":
		return true
	case lower == "google-services.json" || lower == "googleservice-info.plist":
		return true
	case strings.HasSuffix(lower, ".jks") || strings.HasSuffix(lower, ".keystore") ||
		strings.HasSuffix(lower, ".p12") || strings.HasSuffix(lower, ".pfx"):
		return true
	case strings.HasSuffix(lower, ".pem") || strings.Contains(lower, "service-account") ||
		strings.Contains(lower, "credentials.json") || lower == ".npmrc" || lower == ".pypirc":
		return true
	}
	return false
}
