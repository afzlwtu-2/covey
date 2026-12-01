package publicshare

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// shareFS confines every lookup with os.Root. A file share exposes a virtual
// root folder that contains only the shared file.
type shareFS struct {
	root   *os.Root
	single string // visible name of a shared file
	real   string // its name on disk, which an alias can hide
}

var errNotFound = fs.ErrNotExist

func openShareFS(s *Share) (*shareFS, error) {
	if s.Kind == "directory" {
		root, err := os.OpenRoot(s.Path)
		if err != nil {
			return nil, err
		}
		return &shareFS{root: root}, nil
	}
	root, err := os.OpenRoot(filepath.Dir(s.Path))
	if err != nil {
		return nil, err
	}
	fsys := &shareFS{root: root, single: filepath.Base(s.Path), real: filepath.Base(s.Path)}
	if s.Alias != "" {
		fsys.single = s.Alias
	}
	info, err := root.Lstat(fsys.real)
	if err != nil || !info.Mode().IsRegular() {
		root.Close()
		return nil, errNotFound
	}
	return fsys, nil
}

func (f *shareFS) Close() error { return f.root.Close() }

// clean converts a slash-separated virtual path into a root-relative path.
func clean(virtual string) (string, error) {
	p := path.Clean("/" + virtual)
	if p == "/" {
		return ".", nil
	}
	rel := strings.TrimPrefix(p, "/")
	if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\\x00") {
		return "", errNotFound
	}
	return rel, nil
}

func (f *shareFS) allowed(rel string) bool {
	return f.single == "" || rel == "." || rel == f.single
}

// onDisk maps the visible name of a shared file to its real name.
func (f *shareFS) onDisk(rel string) string {
	if f.single != "" && rel == f.single {
		return f.real
	}
	return rel
}

// named shows a file under its alias.
type named struct {
	fs.FileInfo
	name string
}

func (n named) Name() string { return n.name }

func (f *shareFS) visible(info fs.FileInfo) fs.FileInfo {
	if f.single != "" && f.single != f.real {
		return named{info, f.single}
	}
	return info
}

func (f *shareFS) Stat(rel string) (fs.FileInfo, error) {
	if !f.allowed(rel) {
		return nil, errNotFound
	}
	if f.single != "" && rel == "." {
		return virtualDir{}, nil
	}
	info, err := f.root.Lstat(f.onDisk(rel))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return nil, errNotFound
	}
	return f.visible(info), nil
}

// ReadDir lists regular files and folders. Symbolic links and special files are hidden.
func (f *shareFS) ReadDir(rel string) ([]fs.FileInfo, error) {
	if f.single != "" {
		if rel != "." {
			return nil, errNotFound
		}
		info, err := f.root.Lstat(f.real)
		if err != nil {
			return nil, err
		}
		return []fs.FileInfo{f.visible(info)}, nil
	}
	dir, err := f.root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]fs.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() && !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err == nil {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir() != out[j].IsDir() {
			return out[i].IsDir()
		}
		return strings.ToLower(out[i].Name()) < strings.ToLower(out[j].Name())
	})
	return out, nil
}

// OpenFile opens a regular file and rejects anything else after opening.
func (f *shareFS) OpenFile(rel string) (*os.File, fs.FileInfo, error) {
	if !f.allowed(rel) || rel == "." {
		return nil, nil, errNotFound
	}
	disk := f.onDisk(rel)
	if info, err := f.root.Lstat(disk); err != nil || !info.Mode().IsRegular() {
		return nil, nil, errNotFound
	}
	file, err := f.root.Open(disk)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, errNotFound
	}
	return file, f.visible(info), nil
}

// Walk visits regular files below rel in lexical order without following links.
func (f *shareFS) Walk(rel string, visit func(rel string, info fs.FileInfo) error) error {
	info, err := f.Stat(rel)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return visit(rel, info)
	}
	if f.single != "" {
		single, err := f.root.Lstat(f.real)
		if err != nil {
			return err
		}
		return visit(f.single, f.visible(single))
	}
	return fs.WalkDir(f.root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == rel {
				return err
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		return visit(p, info)
	})
}

type virtualDir struct{}

func (virtualDir) Name() string       { return "/" }
func (virtualDir) Size() int64        { return 0 }
func (virtualDir) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (virtualDir) ModTime() time.Time { return time.Time{} }
func (virtualDir) IsDir() bool        { return true }
func (virtualDir) Sys() any           { return nil }

func isNotFound(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)
}
