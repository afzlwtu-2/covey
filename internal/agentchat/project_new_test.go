// Tests New Project and workspace roots: targets in ~/@Projects and added roots, folder and Git creation, no overwrite, and the project catalog listing an added root's projects with home-relative paths.
package agentchat

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newProjectsHome(t *testing.T) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	for _, d := range []string{"@Projects/@Firm/@Sub/@Deep", "@Projects/@Firm/app/@Inner", "@Projects/mine/app/.git", "@Projects/gymfi/@BE", "@Teresol/@Ops", "@Teresol/uc/@Designer", "@Teresol/camunda"} {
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
	// Workspaces sit directly in ~/@Projects, subworkspaces directly in a workspace; any
	// other @ folder (in a plain folder, a project or a subworkspace) is just a folder.
	if want := []string{"@Projects<", "@Projects/@Firm<@Projects", "@Projects/@Firm/@Sub<@Projects/@Firm"}; !slices.Equal(got, want) {
		t.Errorf("targets %v, want %v", got, want)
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
	// An added root is a workspace: its @ folders are subworkspaces; uc/@Designer is not.
	if want := []string{"@Projects<", "@Projects/@Firm<@Projects", "@Projects/@Firm/@Sub<@Projects/@Firm", "@Teresol<", "@Teresol/@Ops<@Teresol"}; !slices.Equal(got, want) {
		t.Errorf("targets %v, want %v", got, want)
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
	// Workspaces and subworkspaces only: uc/@Designer and app/@Inner are plain folders, and
	// @Firm/@Sub/@Deep (inside a subworkspace) is too.
	if !slices.Equal(ws, []string{"@Firm", "@Firm/@Sub", "@Teresol", "@Teresol/@Ops"}) {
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
	// A subworkspace is listed as a workspace item of its own, with itself as its workspace.
	sub := false
	for _, it := range items {
		if it.Relative == "@Firm/@Sub" {
			sub = it.IsWorkspace && it.Workspace == "@Firm/@Sub"
		}
		if it.Relative == "@Firm/@Sub/@Deep" && it.IsWorkspace {
			t.Fatalf("@Deep is a plain folder: %+v", it)
		}
	}
	if !sub {
		t.Fatalf("@Firm/@Sub missing or not a workspace in %+v", items)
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

func TestRemoveWorkspaceDeletesOnlyEmptyOnesAndUnlinksHomes(t *testing.T) {
	m, home := newProjectsHome(t)
	if _, err := m.SaveWorkspaceRoots([]string{"~/@Teresol"}); err != nil {
		t.Fatal(err)
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(home, rel))
		return err == nil
	}
	// Folders with anything in them, unknown names, ~/@Projects itself and Personal stay.
	for _, bad := range []string{"", "@Firm", "@Firm/@Sub", "@Projects", "gymfi/@BE", "Nowhere", "../@Teresol", "Personal"} {
		if err := m.RemoveWorkspace(bad); err == nil {
			t.Errorf("removed %q", bad)
		}
	}
	if err := os.Remove(filepath.Join(home, "@Projects/@Firm/@Sub/@Deep")); err != nil {
		t.Fatal(err)
	}
	m.sessions["s"] = &Session{m: m, info: Info{ID: "s", Workspace: "Firm/Sub"}}
	if err := m.RemoveWorkspace("@Firm/@Sub"); err == nil || !exists("@Projects/@Firm/@Sub") {
		t.Fatalf("a subworkspace with chats was removed: %v", err)
	}
	delete(m.sessions, "s")
	// Over the API, as the app asks for it.
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("POST", Prefix+"/workspaces/remove", strings.NewReader(`{"workspace":"@Firm/@Sub"}`)))
	if rec.Code != 200 || exists("@Projects/@Firm/@Sub") {
		t.Fatalf("empty subworkspace kept: %d %s", rec.Code, rec.Body)
	}
	if _, err := m.SaveWorkspaces([]string{"Personal", "Teresol", "Gymfi", "Faisal"}); err != nil {
		t.Fatal(err)
	}
	// A home is unlinked with its files kept, and the saved name of the same workspace goes too.
	if err := m.RemoveWorkspace("@Teresol"); err != nil || !exists("@Teresol/camunda") {
		t.Fatalf("unlink: %v", err)
	}
	if got := m.WorkspaceRoots(); !slices.Equal(got, []string{"@Projects"}) {
		t.Fatalf("roots %v", got)
	}
	if got := m.Workspaces(); !slices.Equal(got, []string{"Personal", "Gymfi", "Faisal"}) {
		t.Fatalf("names %v", got)
	}
	// A name with chats stays; the last name removed does not bring the defaults back.
	m.sessions["g"] = &Session{m: m, info: Info{ID: "g", Workspace: "Gymfi"}}
	if err := m.RemoveWorkspace("Gymfi"); err == nil {
		t.Fatal("a workspace with chats was removed")
	}
	if _, err := m.SaveWorkspaces([]string{"Faisal"}); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveWorkspace("faisal"); err != nil || !slices.Equal(m.Workspaces(), []string{"Personal"}) {
		t.Fatalf("names %v, %v", m.Workspaces(), err)
	}
}

func TestChatsInAWorkspaceFolderBelongToIt(t *testing.T) {
	m, home := newProjectsHome(t)
	if _, err := m.SaveWorkspaceRoots([]string{"~/@Teresol"}); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{
		"@Projects/@Firm/app": "Firm", "@Projects/@Firm/@Sub/@Deep": "Firm/Sub", "@Teresol/uc/@Designer": "Teresol",
		"@Projects/mine/app": "", "@Projects": "", "@Teresolish": "",
	} {
		if got := m.folderWorkspace(filepath.Join(home, rel)); got != want {
			t.Errorf("%s is in %q, want %q", rel, got, want)
		}
	}
}

// A new device offers Personal only; one with chats keeps the names they are in.
func TestWorkspaceNamesComeFromTheOwner(t *testing.T) {
	state := t.TempDir()
	m := NewManager(state, nil)
	if got := m.Workspaces(); !slices.Equal(got, []string{"Personal"}) {
		t.Fatalf("new device: %v", got)
	}
	m.sessions["a"] = &Session{m: m, info: Info{ID: "a", Workspace: "Gymfi"}}
	m.sessions["b"] = &Session{m: m, info: Info{ID: "b", Workspace: "personal"}}
	m.keepUsedWorkspaces()
	if got := NewManager(state, nil).Workspaces(); !slices.Equal(got, []string{"Personal", "Gymfi"}) {
		t.Fatalf("with chats: %v", got)
	}
	// Names the owner saved are left alone.
	if _, err := m.SaveWorkspaces([]string{"Work"}); err != nil {
		t.Fatal(err)
	}
	m.keepUsedWorkspaces()
	if got := m.Workspaces(); !slices.Equal(got, []string{"Work"}) {
		t.Fatalf("saved: %v", got)
	}
}
