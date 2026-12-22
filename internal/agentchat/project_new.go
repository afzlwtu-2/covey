// New projects and workspace roots: ~/@Projects is always a root and every @-folder in it a workspace; the owner can add more roots by path (~/@Teresol), New Project creates a folder (with Git) in a root, a workspace or a subworkspace, and an empty workspace can be removed.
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
		// Workspaces are the @ folders directly in ~/@Projects; an added root (~/@Teresol) is
		// itself a workspace. Subworkspaces are the @ folders directly in a workspace. An @
		// folder anywhere else (gymfi/@BE) is just a folder.
		if root == defaultWorkspaceRoot {
			for _, ws := range atChildren(m.home(), root) {
				out = append(out, ProjectTarget{Path: ws, Root: root, Parent: root})
				for _, sub := range atChildren(m.home(), ws) {
					out = append(out, ProjectTarget{Path: sub, Root: root, Parent: ws})
				}
			}
		} else {
			for _, sub := range atChildren(m.home(), root) {
				out = append(out, ProjectTarget{Path: sub, Root: root, Parent: root})
			}
		}
	}
	return out
}

// atChildren lists the @ folders directly inside home/rel, as home-relative paths.
func atChildren(home, rel string) []string {
	entries, err := os.ReadDir(filepath.Join(home, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if name := e.Name(); e.IsDir() && strings.HasPrefix(name, "@") && len(name) > 1 {
			out = append(out, path.Join(rel, name))
		}
	}
	return out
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

// workspaceName is a workspace as people say it: its folders without the @ (@Firm/@Sub is
// Firm/Sub). The app names and compares workspaces the same way.
func workspaceName(ws string) string {
	parts := strings.Split(strings.TrimSpace(ws), "/")
	for i, p := range parts {
		if len(p) > 1 {
			parts[i] = strings.TrimPrefix(p, "@")
		}
	}
	return strings.Join(parts, "/")
}

func sameWorkspace(a, b string) bool {
	return strings.EqualFold(workspaceName(a), workspaceName(b))
}

// workspaceOf is the workspace a target is listed as (@Firm/@Sub, @Teresol), "" for ~/@Projects.
func (t ProjectTarget) workspaceOf() string {
	if t.Path == defaultWorkspaceRoot {
		return ""
	}
	return strings.TrimPrefix(t.Path, defaultWorkspaceRoot+"/")
}

// folderWorkspace names the workspace folder dir is in (the innermost one), or "".
func (m *Manager) folderWorkspace(dir string) string {
	rel, err := filepath.Rel(filepath.Clean(m.home()), filepath.Clean(dir))
	if err != nil {
		return ""
	}
	rel = filepath.ToSlash(rel)
	best := ""
	for _, t := range m.ProjectTargets() {
		ws := t.workspaceOf()
		if ws != "" && len(ws) > len(best) && (rel == t.Path || strings.HasPrefix(rel, t.Path+"/")) {
			best = ws
		}
	}
	return workspaceName(best)
}

// RemoveWorkspace removes a workspace the owner no longer wants. An added root is only
// unlinked (its folder and files stay); an @-folder is deleted when it is empty and refused
// otherwise; a name is dropped from the saved list. A workspace that still has chats keeps
// its name, since the chats say they are in it. Personal holds chats without a workspace and
// always stays.
func (m *Manager) RemoveWorkspace(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: pick a workspace to remove", ErrBadRequest)
	}
	chats := 0
	for _, s := range m.List() {
		if sameWorkspace(s.Workspace, name) {
			chats++
		}
	}
	found := false
	for _, t := range m.ProjectTargets() {
		ws := t.workspaceOf()
		if ws == "" || !sameWorkspace(ws, name) {
			continue
		}
		found = true
		if t.Parent == "" {
			s := m.Settings()
			s.WorkspaceRoots = slices.DeleteFunc(slices.Clone(s.WorkspaceRoots), func(r string) bool { return r == t.Path })
			if err := m.SaveSettings(s); err != nil {
				return err
			}
			continue
		}
		if chats > 0 {
			return fmt.Errorf("%w: %s still has chats; move or delete them first", ErrBadRequest, workspaceName(ws))
		}
		dir := filepath.Join(m.home(), filepath.FromSlash(t.Path))
		if entries, err := os.ReadDir(dir); err != nil {
			return errors.Join(ErrBadRequest, err)
		} else if len(entries) > 0 {
			return fmt.Errorf("%w: ~/%s is not empty; move or delete what is in it first", ErrBadRequest, t.Path)
		}
		// Remove (never RemoveAll) also refuses a folder that got a file since the check.
		if err := os.Remove(dir); err != nil {
			return fmt.Errorf("%w: ~/%s could not be deleted: %v", ErrBadRequest, t.Path, err)
		}
	}
	saved := m.Workspaces()
	if !slices.ContainsFunc(saved, func(w string) bool { return sameWorkspace(w, name) }) {
		if !found {
			return fmt.Errorf("%w: there is no workspace %s on this device", ErrBadRequest, workspaceName(name))
		}
		return nil
	}
	if sameWorkspace(name, "Personal") {
		if found {
			return nil
		}
		return fmt.Errorf("%w: Personal holds chats without a workspace, so it stays", ErrBadRequest)
	}
	if chats > 0 {
		if found {
			return nil
		}
		return fmt.Errorf("%w: %s still has chats; move or delete them first", ErrBadRequest, workspaceName(name))
	}
	left := slices.DeleteFunc(slices.Clone(saved), func(w string) bool { return sameWorkspace(w, name) })
	if len(left) == 0 {
		left = []string{"Personal"} // an empty list would bring the default names back
	}
	_, err := m.SaveWorkspaces(left)
	return err
}

// projectNewRoutes serves New Project, the workspace roots and removing a workspace.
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
	mux.HandleFunc("POST "+Prefix+"/workspaces/remove", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Workspace string `json:"workspace"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := m.RemoveWorkspace(req.Workspace); err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"workspaces": m.Workspaces(), "roots": m.WorkspaceRoots()})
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
