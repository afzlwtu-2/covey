// Tests New Project and workspace roots: targets in ~/@Projects and added roots, folder and Git creation, no overwrite, and the project catalog listing an added root's projects with home-relative paths.
package agentchat

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func newProjectsHome(t *testing.T) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	for _, d := range []string{"@Projects/@Firm/@Sub", "@Projects/mine/app/.git", "@Projects/gymfi/@BE", "@Teresol/uc/@Designer", "@Teresol/camunda"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := NewManager(t.TempDir(), &Launcher{Env: func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + home} }})
	return m, home
}

func targetPaths(m *Manager) []string {
	var out []string
	for _, t := range m.ProjectTargets() {
		out = append(out, t.Path+"<"+t.Parent)
	}
	return out
}

func TestProjectTargetsAndAddedRoots(t *testing.T) {
	m, home := newProjectsHome(t)
	got := targetPaths(m)
	for _, want := range []string{"@Projects<", "@Projects/@Firm<@Projects", "@Projects/@Firm/@Sub<@Projects/@Firm", "@Projects/gymfi/@BE<@Projects"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	if slices.ContainsFunc(got, func(s string) bool { return filepath.Base(s) == "app<@Projects" }) {
		t.Errorf("a project is not a workspace: %v", got)
	}
	for _, bad := range []string{"/etc", "~/.ssh", "~", "../x", "~/@Missing"} {
		if _, err := m.SaveWorkspaceRoots([]string{bad}); err == nil {
			t.Errorf("root %q accepted", bad)
		}
	}
	roots, err := m.SaveWorkspaceRoots([]string{"~/@Teresol", filepath.Join(home, "@Teresol"), "@Projects"})
	if err != nil || !slices.Equal(roots, []string{"@Projects", "@Teresol"}) {
		t.Fatalf("roots %v, %v", roots, err)
	}
	got = targetPaths(m)
	for _, want := range []string{"@Teresol<", "@Teresol/uc/@Designer<@Teresol"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
}

func TestCreateProjectMakesAFolderWithGitAndNeverOverwrites(t *testing.T) {
	m, home := newProjectsHome(t)
	if _, err := m.CreateProject("@Elsewhere", "x"); err == nil {
		t.Fatal("created outside the workspaces")
	}
	for _, bad := range []string{"", "a/b", "..", ".hidden"} {
		if _, err := m.CreateProject("@Projects/@Firm", bad); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	dir, err := m.CreateProject("@Projects/@Firm/@Sub", "shop")
	if err != nil || dir != filepath.Join(home, "@Projects/@Firm/@Sub/shop") {
		t.Fatalf("dir %q, %v", dir, err)
	}
	if _, err := exec.LookPath("git"); err == nil {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			t.Errorf("no Git repository: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateProject("@Projects/@Firm/@Sub", "shop"); err == nil {
		t.Fatal("an existing folder was reused")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "keep.txt")); string(b) != "mine" {
		t.Fatal("existing project changed")
	}
}

func TestCatalogListsAnAddedRootsProjects(t *testing.T) {
	m, _ := newProjectsHome(t)
	if _, err := m.SaveWorkspaceRoots([]string{"~/@Teresol"}); err != nil {
		t.Fatal(err)
	}
	items, ws := m.projectCatalog(false)
	if !slices.Contains(ws, "@Teresol") || !slices.Contains(ws, "@Teresol/uc/@Designer") || !slices.Contains(ws, "@Firm") {
		t.Fatalf("workspaces %v", ws)
	}
	found := false
	for _, it := range items {
		if it.Name == "camunda" {
			found = true
			if it.Relative != "@Teresol/camunda" || it.HomeRelative != "@Teresol/camunda" || it.Workspace != "@Teresol" {
				t.Fatalf("camunda: %+v", it)
			}
		}
		if it.Name == "app" && it.HomeRelative != "" {
			t.Fatalf("@Projects items keep @Projects-relative paths: %+v", it)
		}
	}
	if !found {
		t.Fatalf("camunda missing from %+v", items)
	}
}

func TestNewPhoneOffersAndCreatesProjects(t *testing.T) {
	home := t.TempDir()
	m := NewManager(t.TempDir(), &Launcher{Env: func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + home} }})
	if got := targetPaths(m); !slices.Equal(got, []string{"@Projects<"}) {
		t.Fatalf("targets without ~/@Projects: %v", got)
	}
	dir, err := m.CreateProject("@Projects", "first")
	if err != nil || dir != filepath.Join(home, "@Projects", "first") {
		t.Fatalf("%q %v", dir, err)
	}
}
