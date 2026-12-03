package vault

import (
	"errors"
	"io/fs"
	"os"
	"path"

	"golang.org/x/sys/unix"
)

// renameNoReplace moves from to final, both relative to root, and never
// replaces an existing final. The kernel checks and renames in one step
// (RENAME_NOREPLACE), so another writer cannot slip in between. Filesystems
// without that flag (some FUSE mounts) fall back to a check and a rename.
func renameNoReplace(root *os.Root, from, final string) error {
	fromDir, err := root.Open(path.Dir(from))
	if err != nil {
		return err
	}
	defer fromDir.Close()
	toDir, err := root.Open(path.Dir(final))
	if err != nil {
		return err
	}
	defer toDir.Close()
	err = unix.Renameat2(int(fromDir.Fd()), path.Base(from), int(toDir.Fd()), path.Base(final), unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EEXIST), errors.Is(err, unix.ENOTEMPTY):
		return ErrExists
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP):
		if _, err := root.Lstat(final); err == nil {
			return ErrExists
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return root.Rename(from, final)
	default:
		return &os.LinkError{Op: "rename", Old: from, New: final, Err: err}
	}
}
