// Tests polyglot project inspection, redacted file previews, flexible borrow options, and exclusive folder locking.
package agentchat

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInspectPolyglotProjectAndRedactedPreviews(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "@Projects", "demo")
	mustWrite := func(p, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Docs
	mustWrite(filepath.Join(proj, "AGENTS.md"), "# Agent rules\nAlways test.\n")
	mustWrite(filepath.Join(proj, "agents", "INDEX.md"), "# Index\n")
	mustWrite(filepath.Join(proj, "PROGRESS.md"), "# Progress\n")
	mustWrite(filepath.Join(proj, "HANDOFF.md"), "# Handoff\n")

	// Git
	mustWrite(filepath.Join(proj, ".git", "HEAD"), "ref: refs/heads/main\n")

	// Go root
	mustWrite(filepath.Join(proj, "go.mod"), "module example.com/demo\n\ngo 1.24\n\nrequire (\n\tgithub.com/cespare/xxhash/v2 v2.3.0\n)\n")

	// Flutter + Android subproject with external keystore & local.properties
	extKeystore := filepath.Join(home, "release.jks")
	mustWrite(extKeystore, "fake-keystore-bytes")
	mustWrite(filepath.Join(proj, "app", "pubspec.yaml"), "name: demo_app\nenvironment:\n  sdk: ^3.10.0\ndependencies:\n  flutter:\n    sdk: flutter\n  http: ^1.2.0\ndev_dependencies:\n  flutter_test:\n    sdk: flutter\n")
	mustWrite(filepath.Join(proj, "app", "build", "tmp.txt"), "generated")
	mustWrite(filepath.Join(proj, "app", "android", "build.gradle.kts"), "android {\n  compileSdk = 36\n  ndkVersion = \"28.2.13676358\"\n}\ndependencies {\n  implementation(\"androidx.core:core-ktx:1.15.0\")\n}\n")
	mustWrite(filepath.Join(proj, "app", "android", "gradle", "wrapper", "gradle-wrapper.properties"), "distributionUrl=https\\://services.gradle.org/distributions/gradle-9.5.0-all.zip\n")
	mustWrite(filepath.Join(proj, "app", "android", "local.properties"), "sdk.dir=/home/user/Android/sdk\nflutter.sdk=/home/user/flutter\n")
	mustWrite(filepath.Join(proj, "app", "android", "key.properties"), "storePassword=supersecret\nkeyPassword=anothersecret\nstoreFile="+extKeystore+"\n")

	// Node subproject with node_modules & .env
	mustWrite(filepath.Join(proj, "web", "package.json"), `{"name":"web","dependencies":{"next":"15.0.0","react":"19.0.0"},"devDependencies":{"typescript":"5.7.0"}}`)
	mustWrite(filepath.Join(proj, "web", "node_modules", "pkg", "index.js"), "module.exports = 1;")
	mustWrite(filepath.Join(proj, "web", ".next", "cache.txt"), "next-gen")
	mustWrite(filepath.Join(proj, ".env"), "API_KEY=sk-live-12345\n# comment\nPORT=8080\n")

	// Rust subproject
	mustWrite(filepath.Join(proj, "relay", "Cargo.toml"), "[package]\nname = \"relay\"\nedition = \"2021\"\n\n[dependencies]\ntokio = { version = \"1.40\", features = [\"full\"] }\n")
	mustWrite(filepath.Join(proj, "relay", "target", "debug", "bin"), "rust-gen")

	m := newInspectTestManager(t, home)
	info, err := m.InspectProject(proj)
	if err != nil {
		t.Fatalf("InspectProject: %v", err)
	}
	if !info.HasGit || info.GitBranch != "main" || !info.CanBorrow || info.ProjectsRel != "demo" {
		t.Fatalf("unexpected project metadata: %+v", info)
	}
	docNames := make([]string, 0, len(info.Docs))
	for _, d := range info.Docs {
		docNames = append(docNames, d.Relative)
	}
	for _, want := range []string{"AGENTS.md", "agents/INDEX.md", "PROGRESS.md", "HANDOFF.md"} {
		if !slices.Contains(docNames, want) {
			t.Fatalf("missing doc %q in %v", want, docNames)
		}
	}
	stackKinds := map[string]ProjectStack{}
	for _, s := range info.Stacks {
		stackKinds[s.Kind] = s
	}
	for _, want := range []string{"go", "flutter", "android", "node", "rust"} {
		if _, ok := stackKinds[want]; !ok {
			t.Fatalf("missing detected stack %q in %+v", want, info.Stacks)
		}
	}
	if stackKinds["android"].Toolchain["ndk"] != "28.2.13676358" || stackKinds["android"].Toolchain["gradle"] != "9.5.0" {
		t.Fatalf("android toolchain pins missed: %+v", stackKinds["android"].Toolchain)
	}
	if stackKinds["node"].Label != "Node.js (Next.js)" {
		t.Fatalf("expected Next.js label, got %q", stackKinds["node"].Label)
	}

	// Verify borrow options distinguish git, packages, generated, and external keystore.
	optCats := map[string]string{}
	for _, o := range info.BorrowOptions {
		optCats[o.Path] = o.Category
	}
	if optCats[".git"] != "git" || optCats["web/node_modules"] != "packages" ||
		optCats["app/build"] != "generated" || optCats["web/.next"] != "generated" ||
		optCats["relay/target"] != "generated" || optCats[extKeystore] != "external_credential" {
		t.Fatalf("unexpected borrow option categories: %+v", optCats)
	}

	// Verify file preview: AGENTS.md unredacted, .env & key.properties redacted, traversal blocked.
	doc, err := m.ReadProjectFile(proj, "AGENTS.md")
	if err != nil || doc.Redacted || !strings.Contains(doc.Content, "Always test.") {
		t.Fatalf("AGENTS.md preview: %+v, %v", doc, err)
	}
	envPrev, err := m.ReadProjectFile(proj, ".env")
	if err != nil || !envPrev.Redacted || strings.Contains(envPrev.Content, "sk-live-12345") || !strings.Contains(envPrev.Content, "API_KEY=•••") {
		t.Fatalf(".env preview leaked or failed: %+v, %v", envPrev, err)
	}
	if _, err := m.ReadProjectFile(proj, "../release.jks"); err == nil {
		t.Fatal("path traversal was not blocked")
	}
}

func TestProjectBorrowWithOptionsAndExclusiveFolderLock(t *testing.T) {
	ownerHome := t.TempDir()
	borrowerHome := t.TempDir()
	proj := filepath.Join(ownerHome, "@Projects", "poly")
	mustWrite := func(p, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	extKeystore := filepath.Join(ownerHome, "signing.jks")
	mustWrite(extKeystore, "keystore-payload")
	mustWrite(filepath.Join(proj, "main.go"), "package main\n")
	mustWrite(filepath.Join(proj, ".env"), "SECRET=1\n")
	mustWrite(filepath.Join(proj, ".git", "HEAD"), "ref: refs/heads/main\n")
	mustWrite(filepath.Join(proj, "web", "node_modules", "dep", "index.js"), "ok")
	mustWrite(filepath.Join(proj, "relay", "target", "ignored.o"), "generated")

	owner := newInspectTestManager(t, ownerHome)
	borrower := newInspectTestManager(t, borrowerHome)

	// Wire borrower -> owner HTTP handler with PeerHeader set.
	ownerMux := owner.Handler()
	borrower.ProjectRequest = func(ctx context.Context, peer, method, endpoint string, body io.Reader) (*http.Response, error) {
		var buf bytes.Buffer
		if body != nil {
			if _, err := io.Copy(&buf, body); err != nil {
				return nil, err
			}
		}
		req := httptest.NewRequest(method, endpoint, &buf).WithContext(ctx)
		req.Header.Set(PeerHeader, "poco-id")
		rec := httptest.NewRecorder()
		ownerMux.ServeHTTP(rec, req)
		return rec.Result(), nil
	}

	opts := ProjectBorrowOptions{
		IncludeGit:          true,
		IncludePaths:        []string{"web/node_modules"},
		IncludeExternalRefs: []string{extKeystore},
	}
	item, err := borrower.checkoutProject(context.Background(), projectCheckout{
		projectItem: projectItem{Relative: "poly", Peer: "laptop-id"},
		Options:     opts,
	})
	if err != nil || item.Status != "borrowed" {
		t.Fatalf("checkoutProject: %+v, %v", item, err)
	}

	// Verify opted-in .git, web/node_modules, .env, and external keystore arrived; generated target did NOT.
	for _, rel := range []string{"main.go", ".env", ".git/HEAD", "web/node_modules/dep/index.js"} {
		if _, err := os.Stat(filepath.Join(item.Path, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected borrowed file %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(item.Path, "relay", "target", "ignored.o")); !os.IsNotExist(err) {
		t.Fatalf("unselected generated file should not be borrowed")
	}
	if b, err := os.ReadFile(filepath.Join(item.Secrets, "external", "signing.jks")); err != nil || string(b) != "keystore-payload" {
		t.Fatalf("external keystore missing in secrets: %q, %v", string(b), err)
	}

	// Verify exclusive folder lock on owner: lent state reported, Create blocked, 2nd borrow blocked.
	if loan := owner.folderLentTo(proj); loan == nil || loan.Status != "lent" {
		t.Fatalf("expected owner folder locked as lent, got %+v", loan)
	}
	if _, err := owner.Create(CreateRequest{Provider: "claude", Cwd: proj}); err == nil || !strings.Contains(err.Error(), "currently lent") {
		t.Fatalf("expected Create to be blocked by folder lock, got: %v", err)
	}
	if _, err := owner.ownerProject(context.Background(), "other-peer", projectCheckout{
		projectItem: projectItem{Relative: "poly", ID: newID()},
	}); err == nil {
		t.Fatal("expected second concurrent loan of same folder to fail")
	}

	// Edit on borrower and return to owner; verify edit arrives and lock is released!
	mustWrite(filepath.Join(item.Path, "main.go"), "package main\n// edited on termux\n")
	ret, err := borrower.returnProject(context.Background(), item.ID)
	if err != nil || ret.Status != "returned" {
		t.Fatalf("returnProject: %+v, %v", ret, err)
	}
	if b, err := os.ReadFile(filepath.Join(proj, "main.go")); err != nil || !strings.Contains(string(b), "edited on termux") {
		t.Fatalf("owner did not receive returned edit: %q, %v", string(b), err)
	}
	if loan := owner.folderLentTo(proj); loan != nil {
		t.Fatalf("expected owner folder unlocked after return, got %+v", loan)
	}
}

func newInspectTestManager(t *testing.T, home string) *Manager {
	t.Helper()
	return NewManager(t.TempDir(), &Launcher{
		Env: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} },
	})
}

func TestRecursiveGitignoreFiltersBorrowWhileProtectingEnvAndAllowingOptIn(t *testing.T) {
	ownerHome := t.TempDir()
	borrowerHome := t.TempDir()
	proj := filepath.Join(ownerHome, "@Projects", "giapp")
	mustWrite := func(p, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Root .gitignore ignores custom_gen/, *.log (except keep.log), AND .env + key.properties!
	mustWrite(filepath.Join(proj, ".gitignore"), "custom_gen/\n*.log\n!keep.log\n.env\nkey.properties\n")
	mustWrite(filepath.Join(proj, "src", "main.go"), "package main\n")
	mustWrite(filepath.Join(proj, "keep.log"), "kept\n")
	mustWrite(filepath.Join(proj, "debug.log"), "ignored\n")
	mustWrite(filepath.Join(proj, ".env"), "TOKEN=abc\n")
	mustWrite(filepath.Join(proj, "key.properties"), "storePassword=pw\n")
	mustWrite(filepath.Join(proj, "custom_gen", "a.bin"), "gen")

	// Nested subdir .gitignore ignores scratch/ inside web/
	mustWrite(filepath.Join(proj, "web", ".gitignore"), "scratch/\n")
	mustWrite(filepath.Join(proj, "web", "app.js"), "console.log(1)\n")
	mustWrite(filepath.Join(proj, "web", "scratch", "tmp.txt"), "ignored-sub")

	owner := newInspectTestManager(t, ownerHome)
	borrower := newInspectTestManager(t, borrowerHome)

	// Inspect must detect both root custom_gen and nested web/scratch from .gitignore.
	info, err := owner.InspectProject(proj)
	if err != nil {
		t.Fatalf("InspectProject: %v", err)
	}
	foundOpts := map[string]string{}
	for _, o := range info.BorrowOptions {
		foundOpts[o.Path] = o.Label
	}
	if !strings.Contains(foundOpts["custom_gen"], ".gitignore") || !strings.Contains(foundOpts["web/scratch"], ".gitignore") {
		t.Fatalf("expected .gitignore dirs in borrow options, got %+v", foundOpts)
	}

	ownerMux := owner.Handler()
	borrower.ProjectRequest = func(ctx context.Context, peer, method, endpoint string, body io.Reader) (*http.Response, error) {
		var buf bytes.Buffer
		if body != nil {
			if _, err := io.Copy(&buf, body); err != nil {
				return nil, err
			}
		}
		req := httptest.NewRequest(method, endpoint, &buf).WithContext(ctx)
		req.Header.Set(PeerHeader, "poco-id")
		rec := httptest.NewRecorder()
		ownerMux.ServeHTTP(rec, req)
		return rec.Result(), nil
	}

	// Borrow opting into custom_gen while leaving web/scratch and debug.log excluded.
	item, err := borrower.checkoutProject(context.Background(), projectCheckout{
		projectItem: projectItem{Relative: "giapp", Peer: "laptop-id"},
		Options:     ProjectBorrowOptions{IncludePaths: []string{"custom_gen"}},
	})
	if err != nil {
		t.Fatalf("checkoutProject: %v", err)
	}
	for _, want := range []string{"src/main.go", "keep.log", ".env", "key.properties", "web/app.js", "custom_gen/a.bin"} {
		if _, err := os.Stat(filepath.Join(item.Path, filepath.FromSlash(want))); err != nil {
			t.Fatalf("expected %s to be borrowed: %v", want, err)
		}
	}
	for _, omit := range []string{"debug.log", "web/scratch/tmp.txt"} {
		if _, err := os.Stat(filepath.Join(item.Path, filepath.FromSlash(omit))); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be omitted by .gitignore", omit)
		}
	}
}

func TestProjectCatalogDiscoversAtWorkspacesAndGitignoreProjects(t *testing.T) {
	home := t.TempDir()
	mustWrite := func(p, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Top-level @ workspace with two subdirectories (including a nested src/ folder that must NOT be emitted)
	mustWrite(filepath.Join(home, "@Projects", "@Firmawares", "poco", "README.md"), "poco")
	mustWrite(filepath.Join(home, "@Projects", "@Firmawares", "poco", "src", "main.c"), "int main(){}")
	mustWrite(filepath.Join(home, "@Projects", "@Firmawares", "vivo", ".gitignore"), "*.img\n")

	// Plain top-level folder without .gitignore must still appear in ~/@Projects
	mustWrite(filepath.Join(home, "@Projects", "scratch-notes", "index.html"), "<h1>hi</h1>")

	// Nested @ workspace that itself has .gitignore + child dirs
	mustWrite(filepath.Join(home, "@Projects", "gymfi", "@BE", ".gitignore"), "*.log\n")
	mustWrite(filepath.Join(home, "@Projects", "gymfi", "@BE", "Endpoints", ".gitignore"), "dist/\n")
	mustWrite(filepath.Join(home, "@Projects", "gymfi", "@BE", "prod", "README.md"), "prod")

	// Monorepo with nested .gitignore + .ruff_cache/.gitignore trap
	mustWrite(filepath.Join(home, "@Projects", "mine", "covey", ".gitignore"), "artifacts/\n")
	mustWrite(filepath.Join(home, "@Projects", "mine", "covey", "app", ".gitignore"), "build/\n")
	mustWrite(filepath.Join(home, "@Projects", "mine", "covey", ".ruff_cache", ".gitignore"), "*\n")

	m := newInspectTestManager(t, home)
	items, workspaces := m.projectCatalog(true)
	byRel := map[string]projectItem{}
	for _, it := range items {
		byRel[it.Relative] = it
	}
	if !slices.Contains(workspaces, "@Firmawares") || !slices.Contains(workspaces, "gymfi/@BE") || !slices.Contains(workspaces, "mine") {
		t.Fatalf("missing expected workspaces: %v", workspaces)
	}
	if len(workspaces) < 2 || (!strings.HasPrefix(path.Base(workspaces[0]), "@") || !strings.HasPrefix(path.Base(workspaces[1]), "@")) {
		t.Fatalf("expected @ workspaces sorted first, got %v", workspaces)
	}
	if !byRel["@Firmawares"].IsWorkspace || !byRel["gymfi/@BE"].IsWorkspace {
		t.Fatalf("expected @ dirs marked as workspaces: %+v %+v", byRel["@Firmawares"], byRel["gymfi/@BE"])
	}
	if _, ok := byRel["@Firmawares/poco"]; !ok {
		t.Fatalf("expected child dir inside @Firmawares workspace")
	}
	if _, bad := byRel["@Firmawares/poco/src"]; bad {
		t.Fatalf("plain src/ subdir inside @ workspace child must not be emitted as a project")
	}
	if _, ok := byRel["scratch-notes"]; !ok || byRel["scratch-notes"].HasGitignore {
		t.Fatalf("expected plain top-level ~/@Projects folder without .gitignore: %+v", byRel["scratch-notes"])
	}
	if !byRel["@Firmawares/vivo"].HasGitignore || byRel["@Firmawares/vivo"].Workspace != "@Firmawares" {
		t.Fatalf("expected @Firmawares/vivo gitignore project in @Firmawares: %+v", byRel["@Firmawares/vivo"])
	}
	if !byRel["gymfi/@BE/Endpoints"].HasGitignore || byRel["gymfi/@BE/Endpoints"].IsSubproject {
		t.Fatalf("children of @ workspace must be top-level workspace projects, not collapsed subprojects: %+v", byRel["gymfi/@BE/Endpoints"])
	}
	if !byRel["mine/covey"].HasGitignore || byRel["mine/covey"].IsSubproject {
		t.Fatalf("mine/covey must be primary project: %+v", byRel["mine/covey"])
	}
	if !byRel["mine/covey/app"].IsSubproject || byRel["mine/covey/app"].ParentRelative != "mine/covey" {
		t.Fatalf("mine/covey/app must be tagged as subproject of mine/covey: %+v", byRel["mine/covey/app"])
	}
	if _, bad := byRel["mine/covey/.ruff_cache"]; bad {
		t.Fatalf(".ruff_cache/.gitignore trap must never appear in project catalog")
	}
}
