// Package fileutil provides atomic file writes and small string helpers shared across Covey's Go packages.
package fileutil

import (
	"os"
	"path/filepath"
	"strings"
)

// WriteAtomic writes data to path via a synced temp file in the same directory and an atomic rename.
func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// WriteAtomicSyncDir writes path atomically and fsyncs its parent directory so the rename is durable.
func WriteAtomicSyncDir(path string, data []byte, mode os.FileMode) error {
	if err := WriteAtomic(path, data, mode); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

// FirstNonEmpty returns the first string in values that contains non-whitespace characters.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
