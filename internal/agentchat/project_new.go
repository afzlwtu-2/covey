// New projects and workspace roots: ~/@Projects is always a root and every @-folder in it a workspace; the owner can add more roots by path (~/@Teresol), and New Project creates a folder (with Git) in a root, a workspace or a subworkspace.
package agentchat

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// defaultWorkspaceRoot is the root every device has, relative to home.
const defaultWorkspaceRoot = "@Projects"

// ProjectTarget is a folder New Project can create a project in: a root, a workspace in it
// (an @-folder) or a subworkspace (an @-folder inside a workspace). Paths are relative to home.
type ProjectTarget struct {
	Path   string `json:"path"`
	Root   string `json:"root"`
	Parent string `json:"parent,omitempty"` // the workspace or root it sits in ("" for a root)
}

// WorkspaceRoots are the folders holding the owner's projects, relative to home:
// @Projects first, then the roots the owner added.
func (m *Manager) WorkspaceRoots() []string {
	roots := []string{defaultWorkspaceRoot}
	for _, r := range m.Settings().WorkspaceRoots {
		if r != "" && !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	return roots
}

// homeRelativeRoot turns what the owner typed (~/@Teresol, /home/me/@Teresol, @Teresol) into a
// folder relative to home, refusing paths outside home and private folders.
func (m *Manager) homeRelativeRoot(raw string) (string, error) {
	home := filepath.Clean(m.home())
	p := strings.TrimSpace(raw)
	switch {
	case p == "~" || p == "":
		return "", fmt.Errorf("%w: give a folder inside your home folder", ErrBadRequest)
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(home, p[2:])
	case !filepath.IsAbs(p):
		p = filepath.Join(home, p)
	}
	p = filepath.Clean(p)
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%w: %s is not inside your home folder", ErrBadRequest, raw)
	}
	rel = filepath.ToSlash(rel)
	if !validHomeBorrowPath(rel) || strings.HasPrefix(rel, ".") {
		return "", fmt.Errorf("%w: %s cannot hold projects", ErrBadRequest, raw)
	}
	return rel, nil
}

// SaveWorkspaceRoots keeps the roots the owner added (each must be an existing folder in home).
// @Projects is always a root and is not stored.
func (m *Manager) SaveWorkspaceRoots(list []string) ([]string, error) {
	var roots []string
	for _, raw := range list {
		rel, err := m.homeRelativeRoot(raw)
		if err != nil {
			return nil, err
		}
		if rel == defaultWorkspaceRoot || strings.HasPrefix(rel, defaultWorkspaceRoot+"/") || slices.Contains(roots, rel) {
			continue
		}
		if st, err := os.Stat(filepath.Join(m.home(), filepath.FromSlash(rel))); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("%w: ~/%s is not a folder", ErrBadRequest, rel)
		}
		roots = append(roots, rel)
	}
	s := m.Settings()
	s.WorkspaceRoots = roots
	if err := m.SaveSettings(s); err != nil {
		return nil, err
	}
	return m.WorkspaceRoots(), nil
}

// ProjectTargets lists every root, its workspaces (@-folders at any depth up to three, not
// inside a project) and their subworkspaces, for New Project's pickers.
func (m *Manager) ProjectTargets() []ProjectTarget {
	var out []ProjectTarget
	for _, root := range m.WorkspaceRoots() {
		base := filepath.Join(m.home(), filepath.FromSlash(root))
		if st, err := os.Stat(base); err != nil || !st.IsDir() {
			// ~/@Projects is offered even before it exists (a new phone): the first
			// project creates it. An added root that went away is left out.
			if root == defaultWorkspaceRoot {
				out = append(out, ProjectTarget{Path: root, Root: root})
			}
			continue
		}
		out = append(out, ProjectTarget{Path: root, Root: root})
		var walk func(rel, parent string, depth int)
		walk = func(rel, parent string, depth int) {
			if depth > 3 || len(out) > 300 {
				return
			}
			entries, err := os.ReadDir(filepath.Join(m.home(), filepath.FromSlash(rel)))
			if err != nil {
				return
			}
			for _, e := range entries {
				name := e.Name()
				if !e.IsDir() || strings.HasPrefix(name, ".") || omitProjectEntry(name, true) {
					continue
				}
				child := path.Join(rel, name)
				if strings.HasPrefix(name, "@") {
					out = append(out, ProjectTarget{Path: child, Root: root, Parent: parent})
					walk(child, child, depth+1)
					continue
				}
				// A plain folder may hold workspaces (gymfi/@BE), but a project does not.
				if !isProjectDir(filepath.Join(m.home(), filepath.FromSlash(child))) {
					walk(child, parent, depth+1)
				}
			}
		}
		walk(root, root, 1)
	}
	return out
}

func isProjectDir(dir string) bool {
	for _, marker := range []string{".git", ".gitignore", "go.mod", "package.json", "pubspec.yaml", "Cargo.toml", "pyproject.toml"} {
		if _, err := os.Lstat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

// CreateProject makes a new project folder named name in target (a root, workspace or
// subworkspace from ProjectTargets), starts a Git repository there when Git is installed, and
// returns its absolute path. An existing folder is never reused or overwritten.
func (m *Manager) CreateProject(target, name string) (string, error) {
	target = strings.Trim(path.Clean(filepath.ToSlash(strings.TrimSpace(target))), "/")
	if !slices.ContainsFunc(m.ProjectTargets(), func(t ProjectTarget) bool { return t.Path == target }) {
		return "", fmt.Errorf("%w: pick a workspace for the project", ErrBadRequest)
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\\x00") || name == ".." {
		return "", fmt.Errorf("%w: give the project a folder name without slashes", ErrBadRequest)
	}
	if target == defaultWorkspaceRoot {
		if err := os.MkdirAll(filepath.Join(m.home(), defaultWorkspaceRoot), 0o755); err != nil {
			return "", errors.Join(ErrBadRequest, err)
		}
	}
	dir := filepath.Join(m.home(), filepath.FromSlash(target), name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%w: ~/%s/%s already exists", ErrBadRequest, target, name)
		}
		return "", errors.Join(ErrBadRequest, err)
	}
	if git := lookPathIn(envValue(m.Launcher.environ(), "PATH"), "git"); git != "" {
		cmd := exec.Command(git, "init", "-q")
		cmd.Dir = dir
		cmd.Env = m.Launcher.environ()
		_ = cmd.Run() // a folder without Git is still a project; agents can start one later
	}
	return dir, nil
}

// projectNewRoutes serves New Project and the workspace roots.
func (m *Manager) projectNewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/projects/targets", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"roots": m.WorkspaceRoots(), "targets": m.ProjectTargets()})
	})
	mux.HandleFunc("PUT "+Prefix+"/workspace-roots", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Roots []string `json:"roots"`
		}
		if !decode(w, r, &req) {
			return
		}
		roots, err := m.SaveWorkspaceRoots(req.Roots)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"roots": roots, "targets": m.ProjectTargets()})
	})
	mux.HandleFunc("POST "+Prefix+"/projects/new", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Target string `json:"target"`
			Name   string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		dir, err := m.CreateProject(req.Target, req.Name)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"path": dir})
	})
}
