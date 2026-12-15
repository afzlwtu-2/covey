// Filters generated project output and compares verified checkouts with their return deltas.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"covey/internal/files"
	"covey/internal/filesproviders"
	"covey/internal/transfer"
	"covey/protocol"
)

const maxProjectBytes = 1 << 30
const maxProjectEntries = 12000
const maxOptInProjectBytes = 4 << 30
const maxOptInProjectEntries = 150000

// ProjectBorrowOptions configures optional inclusions when borrowing a project folder
// (such as .git history, package folders like node_modules/vendor, generated build folders,
// and external signing/keystore references).
type ProjectBorrowOptions struct {
	IncludeGit          bool     `json:"include_git,omitempty"`
	IncludePaths        []string `json:"include_paths,omitempty"`
	ExcludePaths        []string `json:"exclude_paths,omitempty"`
	IncludeExternalRefs []string `json:"include_external_refs,omitempty"`
}

func (o ProjectBorrowOptions) hasHeavyIncludes() bool {
	return o.IncludeGit || len(o.IncludePaths) > 0
}

func (o ProjectBorrowOptions) normalized() ProjectBorrowOptions {
	cleanList := func(in []string) []string {
		var out []string
		seen := map[string]bool{}
		for _, raw := range in {
			p := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "/"))
			if p == "" || p == "." || filesproviders.ValidPath(p) != nil || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
		slices.Sort(out)
		return out
	}
	var refs []string
	seenRef := map[string]bool{}
	for _, r := range o.IncludeExternalRefs {
		c := filepath.Clean(strings.TrimSpace(r))
		if c == "" || !filepath.IsAbs(c) || seenRef[c] {
			continue
		}
		seenRef[c] = true
		refs = append(refs, c)
	}
	slices.Sort(refs)
	return ProjectBorrowOptions{
		IncludeGit:          o.IncludeGit,
		IncludePaths:        cleanList(o.IncludePaths),
		ExcludePaths:        cleanList(o.ExcludePaths),
		IncludeExternalRefs: refs,
	}
}

func pathMatchesAny(rel string, patterns []string) bool {
	for _, p := range patterns {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

func pathIsAncestorOfAny(rel string, patterns []string) bool {
	for _, p := range patterns {
		if strings.HasPrefix(p, rel+"/") {
			return true
		}
	}
	return false
}

func (o ProjectBorrowOptions) omits(rel, name string, directory bool) bool {
	return o.omitsWithIgnore(rel, name, directory, nil)
}

func (o ProjectBorrowOptions) omitsWithIgnore(rel, name string, directory bool, gi *projectGitignore) bool {
	if name == ".agent-session-lock" || name == ".agent-session-lock.guard" ||
		strings.HasPrefix(name, ".covey-sync-") || name == ".covey-borrowed" {
		return true
	}
	if len(o.ExcludePaths) > 0 && pathMatchesAny(rel, o.ExcludePaths) {
		return true
	}
	if rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return !o.IncludeGit
	}
	if len(o.IncludePaths) > 0 {
		if pathMatchesAny(rel, o.IncludePaths) {
			return false
		}
		if directory && pathIsAncestorOfAny(rel, o.IncludePaths) {
			return false
		}
	}
	if gi != nil && gi.Matches(rel, directory) {
		return true
	}
	return omitProjectEntry(name, directory)
}

var generatedProjectDirs = []string{
	".git", ".covey-borrowed", ".dart_tool", ".gradle", ".kotlin", ".next", ".nuxt",
	".svelte-kit", ".turbo", ".vite", ".parcel-cache", ".gocache", ".pub-cache",
	".cxx", ".externalNativeBuild", ".build", ".cache", ".idea", ".work",
	"node_modules", "build", "dist", "out", "target", "coverage", "Pods", "DerivedData",
}

func omitProjectEntry(name string, directory bool) bool {
	if name == ".agent-session-lock" || name == ".agent-session-lock.guard" ||
		strings.HasPrefix(name, ".covey-sync-") || name == ".git" {
		return true
	}
	if directory {
		return slices.Contains(generatedProjectDirs, name)
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".class", ".dex", ".o", ".rlib", ".rmeta", ".d", ".apk", ".aab", ".profraw", ".test", ".cover", ".tsbuildinfo":
		return true
	}
	return name == ".flutter-plugins-dependencies"
}

func validProjectPath(relative string) bool {
	return relative != "" && relative != "." && filesproviders.ValidPath(relative) == nil &&
		!slices.ContainsFunc(strings.Split(relative, "/"), func(part string) bool {
			return strings.HasPrefix(part, ".covey-") || omitProjectEntry(part, true)
		})
}

type projectView struct {
	filesproviders.Provider
	only map[string]bool // nil means the full filtered tree
	opts ProjectBorrowOptions
	gi   *projectGitignore
}

func (p projectView) List(ctx context.Context, relative, token string, limit int) (protocol.Listing, error) {
	list, err := p.Provider.List(ctx, relative, token, limit)
	if err != nil {
		return list, err
	}
	list.Entries = slices.DeleteFunc(list.Entries, func(e protocol.Entry) bool {
		// Project archives contain regular files. A symlink can reference the
		// owner's installed dependencies or credentials outside this directory.
		return e.Kind != "file" && e.Kind != "directory" ||
			p.opts.omitsWithIgnore(e.Path, e.Name, e.Kind == "directory", p.gi) || p.only != nil && !p.only[e.Path]
	})
	return list, nil
}

// openProject walks directory components under ~/@Projects without following symlinks,
// then pins the final directory for all subsequent manifest, archive and import operations.
func openProject(home, relative string) (*os.File, error) {
	if !validProjectPath(relative) {
		return nil, fmt.Errorf("%w: choose a directory under @Projects", ErrBadRequest)
	}
	return openHomeSubdir(home, append([]string{"@Projects"}, strings.Split(relative, "/")...))
}

// openProjectAt opens any valid non-protected project directory under home without following symlinks.
func openProjectAt(home, homeRelative string) (*os.File, error) {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(homeRelative)), "/"))
	if !validHomeBorrowPath(clean) {
		return nil, fmt.Errorf("%w: choose a valid project folder inside home", ErrBadRequest)
	}
	return openHomeSubdir(home, strings.Split(clean, "/"))
}

func openHomeSubdir(home string, parts []string) (*os.File, error) {
	dir, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		info, err := dir.Lstat(part)
		if err == nil && !info.IsDir() {
			err = errors.New("project folders must be real directories")
		}
		if err != nil {
			dir.Close()
			return nil, err
		}
		next, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	defer dir.Close()
	return dir.Open(".")
}

func projectFD(dir *os.File) string { return fmt.Sprintf("/proc/self/fd/%d", dir.Fd()) }

type projectSnapshot struct {
	Manifest   protocol.Manifest `json:"manifest"`
	Executable []string          `json:"executable,omitempty"`
}

func projectManifest(ctx context.Context, folder string) (projectSnapshot, error) {
	return projectManifestWithOptions(ctx, folder, ProjectBorrowOptions{})
}

func projectManifestWithOptions(ctx context.Context, folder string, opts ProjectBorrowOptions) (projectSnapshot, error) {
	opts = opts.normalized()
	p, err := filesproviders.NewNative("project", folder)
	if err != nil {
		return projectSnapshot{}, err
	}
	defer p.Close()
	entriesLimit := maxProjectEntries
	bytesLimit := int64(maxProjectBytes)
	if opts.hasHeavyIncludes() {
		entriesLimit = maxOptInProjectEntries
		bytesLimit = int64(maxOptInProjectBytes)
	}
	gi := loadProjectGitignore(folder)
	m, err := files.ManifestWithin(ctx, projectView{Provider: p, opts: opts, gi: gi}, ".", entriesLimit, bytesLimit, func(int64) error { return ctx.Err() })
	if err != nil {
		return projectSnapshot{}, err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return projectSnapshot{}, err
	}
	defer root.Close()
	snapshot := projectSnapshot{Manifest: m}
	for _, entry := range m.Entries {
		if entry.Directory {
			continue
		}
		st, err := root.Lstat(entry.Path)
		if err != nil {
			return projectSnapshot{}, err
		}
		if st.Mode().IsRegular() && st.Mode()&0o100 != 0 {
			snapshot.Executable = append(snapshot.Executable, entry.Path)
		}
	}
	return snapshot, nil
}

type projectChanges struct {
	projectSnapshot
	Delete []string `json:"delete,omitempty"`
}

func makeProjectChanges(base, now projectSnapshot) (projectChanges, map[string]bool) {
	changes := projectChanges{projectSnapshot{Manifest: now.Manifest}, nil}
	changes.Manifest.Entries = nil
	changes.Manifest.Bytes = 0
	oldFiles := projectEntries(base.Manifest)
	newFiles := projectEntries(now.Manifest)
	oldExec := projectPaths(base.Executable)
	newExec := projectPaths(now.Executable)
	include := map[string]bool{".": true}
	for name, entry := range newFiles {
		if entry != oldFiles[name] || oldExec[name] != newExec[name] {
			for n := name; n != "."; n = path.Dir(n) {
				include[n] = true
			}
		}
	}
	for name := range oldFiles {
		if _, exists := newFiles[name]; !exists {
			changes.Delete = append(changes.Delete, name)
		}
	}
	slices.Sort(changes.Delete)
	for _, entry := range now.Manifest.Entries {
		if include[entry.Path] {
			changes.Manifest.Entries = append(changes.Manifest.Entries, entry)
			changes.Manifest.Bytes += entry.Size
			if newExec[entry.Path] {
				changes.Executable = append(changes.Executable, entry.Path)
			}
		}
	}
	return changes, include
}

func projectEntries(m protocol.Manifest) map[string]protocol.ManifestEntry {
	out := map[string]protocol.ManifestEntry{}
	for _, e := range m.Entries {
		if !e.Directory {
			out[e.Path] = e
		}
	}
	return out
}

func projectPaths(paths []string) map[string]bool {
	out := make(map[string]bool, len(paths))
	for _, name := range paths {
		out[name] = true
	}
	return out
}

func validProjectSnapshot(s projectSnapshot) bool {
	return validProjectSnapshotWithOptions(s, ProjectBorrowOptions{})
}

func validProjectSnapshotWithOptions(s projectSnapshot, opts ProjectBorrowOptions) bool {
	opts = opts.normalized()
	m := s.Manifest
	entriesLimit := maxProjectEntries
	bytesLimit := int64(maxProjectBytes)
	if opts.hasHeavyIncludes() {
		entriesLimit = maxOptInProjectEntries
		bytesLimit = int64(maxOptInProjectBytes)
	}
	if m.Root != "project" || m.Path != "." || len(m.Excludes) != 0 ||
		len(m.Entries) > entriesLimit || m.Bytes > bytesLimit ||
		transfer.ValidateManifest(m) != nil || !m.Entries[0].Directory {
		return false
	}
	for _, e := range m.Entries {
		if e.Path == "." {
			continue
		}
		if filesproviders.ValidPath(e.Path) != nil || opts.omits(e.Path, path.Base(e.Path), e.Directory) {
			return false
		}
		for cur := path.Dir(e.Path); cur != "." && cur != ""; cur = path.Dir(cur) {
			if opts.omits(cur, path.Base(cur), true) {
				return false
			}
		}
	}
	entries := projectEntries(m)
	for _, e := range s.Executable {
		if _, found := entries[e]; !found {
			return false
		}
	}
	return true
}

func writeProjectTar(ctx context.Context, folder string, only map[string]bool, out io.Writer) error {
	return writeProjectTarWithOptions(ctx, folder, only, ProjectBorrowOptions{}, out)
}

func writeProjectTarWithOptions(ctx context.Context, folder string, only map[string]bool, opts ProjectBorrowOptions, out io.Writer) error {
	src, err := filesproviders.NewNative("project", folder)
	if err != nil {
		return err
	}
	defer src.Close()
	gi := loadProjectGitignore(folder)
	return transfer.WriteTar(ctx, projectView{Provider: src, only: only, opts: opts.normalized(), gi: gi}, ".", "gzip", out,
		func(int64) error { return ctx.Err() })
}

func setProjectModes(folder string, s projectSnapshot) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	executable := projectPaths(s.Executable)
	for _, entry := range s.Manifest.Entries {
		if entry.Directory {
			continue
		}
		before, err := root.Lstat(entry.Path)
		if err != nil {
			return err
		}
		if !before.Mode().IsRegular() {
			return fmt.Errorf("cannot set file permissions on %s", entry.Path)
		}
		f, err := root.Open(entry.Path)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil && !os.SameFile(info, before) {
			err = fmt.Errorf("file changed while setting permissions: %s", entry.Path)
		}
		if err == nil {
			mode := info.Mode().Perm() &^ 0o100
			if executable[entry.Path] {
				mode |= 0o100
			}
			if mode != info.Mode().Perm() {
				err = f.Chmod(mode)
			}
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func projectLocation(root, id, relative string) string {
	return filepath.Join(root, id, "work", path.Base(relative))
}
