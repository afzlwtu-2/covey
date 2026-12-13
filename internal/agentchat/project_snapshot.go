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
			omitProjectEntry(e.Name, e.Kind == "directory") || p.only != nil && !p.only[e.Path]
	})
	return list, nil
}

// openProject walks directory components without following symlinks, then pins
// the final directory for all subsequent manifest, archive and import operations.
func openProject(home, relative string) (*os.File, error) {
	if !validProjectPath(relative) {
		return nil, fmt.Errorf("%w: choose a directory under @Projects", ErrBadRequest)
	}
	dir, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	for _, part := range append([]string{"@Projects"}, strings.Split(relative, "/")...) {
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
	p, err := filesproviders.NewNative("project", folder)
	if err != nil {
		return projectSnapshot{}, err
	}
	defer p.Close()
	m, err := files.ManifestWithin(ctx, projectView{Provider: p}, ".", maxProjectEntries, maxProjectBytes, func(int64) error { return ctx.Err() })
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
	m := s.Manifest
	if m.Root != "project" || m.Path != "." || len(m.Excludes) != 0 ||
		len(m.Entries) > maxProjectEntries || m.Bytes > maxProjectBytes ||
		transfer.ValidateManifest(m) != nil || !m.Entries[0].Directory {
		return false
	}
	for _, e := range m.Entries {
		if e.Path == "." {
			continue
		}
		parent := path.Dir(e.Path)
		if parent != "." && !validProjectPath(parent) || omitProjectEntry(path.Base(e.Path), e.Directory) {
			return false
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
	src, err := filesproviders.NewNative("project", folder)
	if err != nil {
		return err
	}
	defer src.Close()
	return transfer.WriteTar(ctx, projectView{Provider: src, only: only}, ".", "gzip", out,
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
