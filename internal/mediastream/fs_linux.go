//go:build linux

// Linux and Android file operations: hole punching for evicted cache blocks and moves that never replace an existing file.
package mediastream

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// punchHole returns an evicted block's disk space. Filesystems without hole
// punching keep the bytes; the block is refetched and rewritten when needed.
func punchHole(f *os.File, off, n int64) {
	_ = unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, off, n)
}

// moveNoReplace renames src to dst unless dst exists. Filesystems without
// RENAME_NOREPLACE (Android's FUSE shared storage) fall back to a hard link,
// and where links are refused too, to reserving dst with O_EXCL and renaming
// over that empty reservation. A move to another filesystem reports
// errCrossDevice.
func moveNoReplace(src, dst string) error {
	err := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EEXIST):
		return os.ErrExist
	case errors.Is(err, unix.EXDEV):
		return errCrossDevice
	case !unsupported(err):
		return err
	}
	err = os.Link(src, dst)
	switch {
	case err == nil:
		return os.Remove(src)
	case errors.Is(err, os.ErrExist):
		return os.ErrExist
	case errors.Is(err, unix.EXDEV):
		return errCrossDevice
	case !unsupported(err):
		return err
	}
	reserved, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return os.ErrExist
		}
		return err
	}
	reserved.Close()
	if err = os.Rename(src, dst); err != nil {
		os.Remove(dst)
		if errors.Is(err, unix.EXDEV) {
			return errCrossDevice
		}
		return err
	}
	return nil
}

// unsupported reports errors from filesystems that lack an operation.
func unsupported(err error) bool {
	return errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EPERM)
}

// lockDir holds an exclusive lock on dir/.lock while a server uses dir.
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(dir+"/.lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// removeIfUnlocked deletes a cache directory whose server is gone.
func removeIfUnlocked(dir string) {
	unlock, err := lockDir(dir)
	if err != nil {
		return
	}
	os.RemoveAll(dir)
	unlock()
}
