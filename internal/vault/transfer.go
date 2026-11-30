package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/cespare/xxhash/v2"
)

type Summary struct {
	Files   int   `json:"files"`
	Folders int   `json:"folders"`
	Bytes   int64 `json:"bytes"`
	Skipped int   `json:"skipped"`
}

// Import encrypts a local file or folder into vault folder dir. Symbolic links
// and special files are skipped; existing vault items are never replaced.
func (v *Vault) Import(ctx context.Context, local, dir string, sum *Summary) error {
	info, err := os.Lstat(local)
	if err != nil {
		return err
	}
	target := path.Join(cleanPath(dir), filepath.Base(local))
	switch {
	case info.Mode().IsRegular():
		f, err := os.Open(local)
		if err != nil {
			return err
		}
		defer f.Close()
		n, err := v.WriteFile(target, &ctxReader{ctx: ctx, r: f})
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(local), err)
		}
		sum.Files++
		sum.Bytes += n
		return nil
	case info.IsDir():
		if err := v.Mkdir(target); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(local), err)
		}
		sum.Folders++
		entries, err := os.ReadDir(local)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !e.Type().IsRegular() && !e.IsDir() {
				sum.Skipped++
				continue
			}
			if err := v.Import(ctx, filepath.Join(local, e.Name()), target, sum); err != nil {
				return err
			}
		}
		return nil
	default:
		sum.Skipped++
		return nil
	}
}

// Export decrypts a vault file or folder into the local folder dir. Each file
// is written under a temporary name, re-read for an XXH64 check and then
// renamed only if the final name is still free.
func (v *Vault) Export(ctx context.Context, item, dir string, sum *Summary) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entry, err := v.Stat(item)
	if err != nil {
		return err
	}
	if entry.Path == "/" {
		return errors.New("choose a vault file or folder to export")
	}
	return v.export(ctx, root, entry, entry.Name, sum)
}

func (v *Vault) export(ctx context.Context, root *os.Root, entry Entry, rel string, sum *Summary) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if entry.Kind == "directory" {
		if err := root.Mkdir(rel, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("%s: %w", rel, ErrExists)
			}
			return err
		}
		sum.Folders++
		children, err := v.List(entry.Path)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := v.export(ctx, root, child, path.Join(rel, child.Name), sum); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := root.Lstat(rel); err == nil {
		return fmt.Errorf("%s: %w", rel, ErrExists)
	}
	tmp := path.Join(path.Dir(rel), "."+path.Base(rel)+".devicebridge-"+randomName())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	n, want, err := v.ReadFile(entry.Path, &ctxWriter{ctx: ctx, w: f})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = verifyLocal(root, tmp, want, n)
	}
	if err == nil {
		if _, serr := root.Lstat(rel); serr == nil {
			err = fmt.Errorf("%s: %w", rel, ErrExists)
		} else {
			err = root.Rename(tmp, rel)
		}
	}
	if err != nil {
		root.Remove(tmp)
		return fmt.Errorf("%s: %w", rel, err)
	}
	sum.Files++
	sum.Bytes += n
	return nil
}

func verifyLocal(root *os.Root, name string, want uint64, size int64) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	h := xxhash.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if n != size || h.Sum64() != want {
		return errors.New("export verification failed (XXH64 mismatch)")
	}
	return nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c *ctxWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}
