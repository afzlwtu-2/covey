// Folder packages: the desktop app's files as one tar, unpacked beside the other packages without links, escapes or replaced files.
package addonpack

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxTreeFiles = 4000

var errTree = errors.New("invalid files in package")

// walkTree calls visit for each file of a folder package. Only plain files with clean relative
// names are allowed, each once.
func walkTree(raw []byte, visit func(h *tar.Header, r io.Reader) error) error {
	seen := map[string]bool{}
	for t := tar.NewReader(bytes.NewReader(raw)); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !fs.ValidPath(h.Name) || h.Name == "." || strings.ContainsAny(h.Name, "\\\x00") || seen[h.Name] || len(seen) >= maxTreeFiles || h.Size < 0 {
			return errTree
		}
		for dir := path.Dir(h.Name); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return errTree // a file used as a folder
			}
		}
		seen[h.Name] = true
		if err = visit(h, t); err != nil {
			return err
		}
	}
}

// checkTree validates every name and returns the entry program's bytes.
func checkTree(raw []byte, entry string) ([]byte, error) {
	var program []byte
	err := walkTree(raw, func(h *tar.Header, r io.Reader) (err error) {
		if h.Name == entry {
			program, err = io.ReadAll(r)
		}
		return err
	})
	if err == nil && program == nil {
		err = errTree
	}
	return program, err
}

// writeTree unpacks into a temporary folder and renames it to dir in one step.
func writeTree(dir string, raw []byte) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	err = walkTree(raw, func(h *tar.Header, r io.Reader) error {
		file := filepath.Join(tmp, filepath.FromSlash(h.Name))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if h.Mode&0100 != 0 {
			mode = 0700
		}
		out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, r)
		if err == nil {
			err = out.Sync()
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
	if err != nil {
		return err
	}
	if err = os.RemoveAll(dir); err != nil { // a damaged copy being repaired
		return err
	}
	return os.Rename(tmp, dir)
}

// resolveTree returns a folder package's program when all its files have the signed size.
func resolveTree(e Entry) (string, error) {
	damaged := errors.New("installed package is damaged, install it again")
	total := int64(0)
	err := filepath.WalkDir(e.Path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return damaged
		}
		total += info.Size()
		return nil
	})
	program := filepath.Join(e.Path, e.Entry)
	info, ierr := os.Lstat(program)
	if err != nil || ierr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 || total != e.Files {
		return "", damaged
	}
	return program, nil
}

// PackTree makes a folder package's payload from dir, in a stable order and without times.
func PackTree(dir string) ([]byte, error) {
	var out bytes.Buffer
	t := tar.NewWriter(&out)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, p)
		if err != nil || !info.Mode().IsRegular() {
			return errTree
		}
		if err = t.WriteHeader(&tar.Header{Name: filepath.ToSlash(name), Mode: int64(info.Mode().Perm()), Size: info.Size(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(t, f)
		return err
	})
	if err == nil {
		err = t.Close()
	}
	return out.Bytes(), err
}

func treeSize(raw []byte) (total int64) {
	_ = walkTree(raw, func(h *tar.Header, _ io.Reader) error { total += h.Size; return nil })
	return total
}
