// Package archive creates and extracts ZIP and tar archives for the file
// manager. Extraction is confined with os.Root, so entry names such as
// "../x" or links pointing outside cannot write beyond the new folder, and
// results are published by rename without replacing existing items.
package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maxEntries = 1_000_000
	// Keep this much space free on the target filesystem while extracting.
	reserveBytes = 64 << 20
)

var (
	ErrExists      = errors.New("an item with that name already exists")
	ErrUnsupported = errors.New("unsupported archive type; DeviceBridge opens .zip, .tar, .tar.gz/.tgz, .tar.bz2 and .gz")
)

type Summary struct {
	Files   int    `json:"files"`
	Folders int    `json:"folders"`
	Links   int    `json:"links"`
	Bytes   int64  `json:"bytes"`
	Skipped int    `json:"skipped"`
	Path    string `json:"path"`
}

// Format names the archive kind for a file name.
func Format(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"), strings.HasSuffix(lower, ".jar"), strings.HasSuffix(lower, ".apk"):
		return "zip"
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"):
		return "tar.bz2"
	case strings.HasSuffix(lower, ".tar"):
		return "tar"
	case strings.HasSuffix(lower, ".gz"):
		return "gz"
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"), strings.HasSuffix(lower, ".7z"),
		strings.HasSuffix(lower, ".rar"), strings.HasSuffix(lower, ".tar.zst"), strings.HasSuffix(lower, ".xz"):
		return "unsupported"
	}
	return ""
}

// BaseName strips the archive extension: "photos.tar.gz" -> "photos".
func BaseName(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".tar.gz", ".tar.bz2", ".tgz", ".tbz2", ".tar", ".zip", ".jar", ".apk", ".gz"} {
		if strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

func randomSuffix() string {
	var b [6]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// freeName returns name, or "stem (2)ext", "stem (3)ext"… if taken in dir.
func freeName(dir, name string) (string, error) { return uniqueName(dir, name, true) }

// freeDirName numbers a folder name without treating a dot as an extension.
func freeDirName(dir, name string) (string, error) { return uniqueName(dir, name, false) }

func uniqueName(dir, name string, splitExt bool) (string, error) {
	stem, ext := name, ""
	if splitExt {
		lower := strings.ToLower(name)
		if i := strings.LastIndex(lower, ".tar."); i > 0 && (strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tar.bz2")) {
			stem, ext = name[:i], name[i:]
		} else if e := filepath.Ext(name); e != "" && e != name {
			stem, ext = name[:len(name)-len(e)], e
		}
	}
	for i := 1; i < 1000; i++ {
		candidate := name
		if i > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if _, err := os.Lstat(filepath.Join(dir, candidate)); errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", ErrExists
}

// publish renames a staged item into place without replacing an existing one.
func publish(dir, staged, name string) error {
	err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(dir, staged), unix.AT_FDCWD, filepath.Join(dir, name), unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EOPNOTSUPP) {
		// Some Android storage (FUSE) lacks renameat2 flags; check, then rename.
		if _, serr := os.Lstat(filepath.Join(dir, name)); serr == nil {
			return ErrExists
		}
		err = os.Rename(filepath.Join(dir, staged), filepath.Join(dir, name))
	}
	if errors.Is(err, unix.EEXIST) {
		return ErrExists
	}
	return err
}

func freeSpace(dir string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// cleanEntry validates an archive member name and returns a root-relative path.
func cleanEntry(name string) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	clean := path.Clean("/" + name)
	if clean == "/" {
		return "", false
	}
	rel := strings.TrimPrefix(clean, "/")
	if !fs.ValidPath(rel) || strings.ContainsRune(rel, 0) {
		return "", false
	}
	return rel, true
}

func safeMode(mode fs.FileMode, dir bool) fs.FileMode {
	perm := mode.Perm()
	if dir {
		perm |= 0o700
	} else {
		perm |= 0o600
	}
	return perm
}

// extractor writes members below one os.Root and tracks quotas.
type extractor struct {
	ctx      context.Context
	root     *os.Root
	sum      *Summary
	budget   int64
	modTimes map[string]time.Time
}

func (x *extractor) mkdirAll(rel string) error {
	if rel == "." || rel == "" {
		return nil
	}
	return x.root.MkdirAll(rel, 0o755)
}

func (x *extractor) count() error {
	if x.sum.Files+x.sum.Folders+x.sum.Links+x.sum.Skipped >= maxEntries {
		return fmt.Errorf("archive has more than %d entries", maxEntries)
	}
	return x.ctx.Err()
}

func (x *extractor) file(rel string, mode fs.FileMode, mod time.Time, r io.Reader) error {
	if err := x.mkdirAll(path.Dir(rel)); err != nil {
		return err
	}
	f, err := x.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, safeMode(mode, false))
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			// Duplicate members: keep the first one.
			x.sum.Skipped++
			return nil
		}
		return err
	}
	limit := x.budget + 1
	n, err := io.Copy(f, io.LimitReader(ctxReader{x.ctx, r}, limit))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > x.budget {
		return errors.New("not enough free space to extract this archive")
	}
	x.budget -= n
	x.sum.Files++
	x.sum.Bytes += n
	if !mod.IsZero() {
		x.root.Chtimes(rel, mod, mod)
	}
	return nil
}

func (x *extractor) dir(rel string, mod time.Time) error {
	if err := x.root.MkdirAll(rel, 0o755); err != nil {
		return err
	}
	x.sum.Folders++
	if !mod.IsZero() {
		x.modTimes[rel] = mod
	}
	return nil
}

func (x *extractor) link(rel, target string) error {
	if err := x.mkdirAll(path.Dir(rel)); err != nil {
		return err
	}
	// os.Root never follows a link outside the root for later members.
	if err := x.root.Symlink(target, rel); err != nil {
		x.sum.Skipped++
		return nil
	}
	x.sum.Links++
	return nil
}

func (x *extractor) finish() {
	for rel, mod := range x.modTimes {
		x.root.Chtimes(rel, mod, mod)
	}
}

// Extract unpacks archivePath into a new folder in targetDir named after the
// archive ("name", or "name (2)" if taken) and returns its summary.
func Extract(ctx context.Context, archivePath, targetDir string) (Summary, error) {
	var sum Summary
	format := Format(archivePath)
	if format == "" || format == "unsupported" {
		return sum, ErrUnsupported
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		return sum, err
	}
	if !info.Mode().IsRegular() {
		return sum, errors.New("choose an archive file")
	}
	name, err := freeDirName(targetDir, BaseName(filepath.Base(archivePath)))
	if err != nil {
		return sum, err
	}
	staged := ".devicebridge-extract-" + randomSuffix()
	stagedPath := filepath.Join(targetDir, staged)
	if err := os.Mkdir(stagedPath, 0o755); err != nil {
		return sum, err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(stagedPath)
		}
	}()
	root, err := os.OpenRoot(stagedPath)
	if err != nil {
		return sum, err
	}
	defer root.Close()
	budget := freeSpace(targetDir) - reserveBytes
	if budget < 0 {
		budget = 1 << 62
	}
	x := &extractor{ctx: ctx, root: root, sum: &sum, budget: budget, modTimes: map[string]time.Time{}}
	switch format {
	case "zip":
		err = extractZip(x, archivePath)
	case "gz":
		err = extractGzip(x, archivePath)
	default:
		err = extractTar(x, archivePath, format)
	}
	if err != nil {
		return sum, err
	}
	x.finish()
	if format == "gz" {
		// A single compressed file is published as the file itself.
		entries, _ := os.ReadDir(stagedPath)
		if len(entries) == 1 {
			inner := entries[0].Name()
			final, ferr := freeName(targetDir, inner)
			if ferr != nil {
				return sum, ferr
			}
			if err := publish(targetDir, filepath.Join(staged, inner), final); err != nil {
				return sum, err
			}
			sum.Path = filepath.Join(targetDir, final)
			return sum, nil
		}
	}
	if err := publish(targetDir, staged, name); err != nil {
		return sum, err
	}
	keep = true
	sum.Path = filepath.Join(targetDir, name)
	return sum, nil
}

func extractZip(x *extractor, archivePath string) error {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("not a readable ZIP archive: %w", err)
	}
	defer r.Close()
	for _, f := range r.File {
		if err := x.count(); err != nil {
			return err
		}
		rel, ok := cleanEntry(f.Name)
		if !ok {
			x.sum.Skipped++
			continue
		}
		mode := f.Mode()
		switch {
		case mode.IsDir() || strings.HasSuffix(f.Name, "/"):
			if err := x.dir(rel, f.Modified); err != nil {
				return err
			}
		case mode&fs.ModeSymlink != 0:
			rc, err := f.Open()
			if err != nil {
				return err
			}
			target, err := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if err != nil {
				return err
			}
			if err := x.link(rel, string(target)); err != nil {
				return err
			}
		case mode.IsRegular() || mode.Type() == 0:
			rc, err := f.Open()
			if err != nil {
				return err
			}
			err = x.file(rel, mode, f.Modified, rc)
			rc.Close()
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
		default:
			x.sum.Skipped++
		}
	}
	return nil
}

func extractTar(x *extractor, archivePath, format string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	var src io.Reader = f
	switch format {
	case "tar.gz":
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("not a readable gzip archive: %w", err)
		}
		defer gz.Close()
		src = gz
	case "tar.bz2":
		src = bzip2.NewReader(f)
	}
	tr := tar.NewReader(src)
	for {
		if err := x.count(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("archive is damaged: %w", err)
		}
		rel, ok := cleanEntry(h.Name)
		if !ok {
			x.sum.Skipped++
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := x.dir(rel, h.ModTime); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := x.file(rel, fs.FileMode(h.Mode), h.ModTime, tr); err != nil {
				return fmt.Errorf("%s: %w", h.Name, err)
			}
		case tar.TypeSymlink:
			if err := x.link(rel, h.Linkname); err != nil {
				return err
			}
		case tar.TypeLink:
			// Hard links become independent copies of an already extracted file.
			target, ok := cleanEntry(h.Linkname)
			if !ok {
				x.sum.Skipped++
				continue
			}
			src, err := x.root.Open(target)
			if err != nil {
				x.sum.Skipped++
				continue
			}
			err = x.file(rel, fs.FileMode(h.Mode), h.ModTime, src)
			src.Close()
			if err != nil {
				return err
			}
		default:
			// Devices, FIFOs and other special members are never created.
			x.sum.Skipped++
		}
	}
}

func extractGzip(x *extractor, archivePath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("not a readable gzip file: %w", err)
	}
	defer gz.Close()
	name := gz.Name
	if name == "" || strings.ContainsAny(name, "/\\\x00") || name == "." || name == ".." {
		name = BaseName(filepath.Base(archivePath))
	}
	return x.file(name, 0o644, gz.ModTime, gz)
}

// Create writes sources into a new archive in targetDir. format is "zip",
// "tar" or "tar.gz". Symbolic links are stored as links; special files are skipped.
func Create(ctx context.Context, sources []string, targetDir, name, format string) (Summary, error) {
	var sum Summary
	ext := map[string]string{"zip": ".zip", "tar": ".tar", "tar.gz": ".tar.gz"}[format]
	if ext == "" {
		return sum, errors.New("choose zip, tar or tar.gz")
	}
	if len(sources) == 0 {
		return sum, errors.New("select files or folders to compress")
	}
	if name == "" {
		name = filepath.Base(sources[0])
		if len(sources) > 1 {
			name = "Archive"
		}
	}
	if strings.ContainsAny(name, "/\\\x00") || name == "." || name == ".." {
		return sum, errors.New("choose an archive name without slashes")
	}
	if !strings.HasSuffix(strings.ToLower(name), ext) {
		name += ext
	}
	final, err := freeName(targetDir, name)
	if err != nil {
		return sum, err
	}
	for _, src := range sources {
		abs, err := filepath.Abs(src)
		if err != nil {
			return sum, err
		}
		if rel, err := filepath.Rel(abs, targetDir); err == nil && !strings.HasPrefix(rel, "..") {
			return sum, errors.New("save the archive outside the folders being compressed")
		}
	}
	staged := ".devicebridge-archive-" + randomSuffix()
	stagedPath := filepath.Join(targetDir, staged)
	out, err := os.OpenFile(stagedPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return sum, err
	}
	defer os.Remove(stagedPath)
	var w writer
	switch format {
	case "zip":
		w = &zipWriter{zw: zip.NewWriter(out)}
	case "tar":
		w = &tarWriter{tw: tar.NewWriter(out)}
	case "tar.gz":
		gz, _ := gzip.NewWriterLevel(out, gzip.DefaultCompression)
		w = &tarWriter{tw: tar.NewWriter(gz), gz: gz}
	}
	used := map[string]bool{}
	for _, src := range sources {
		base := filepath.Base(src)
		for i := 2; used[base]; i++ {
			base = fmt.Sprintf("%s (%d)", filepath.Base(src), i)
		}
		used[base] = true
		if err := addTree(ctx, w, src, base, &sum); err != nil {
			out.Close()
			return sum, err
		}
	}
	if err := w.Close(); err != nil {
		out.Close()
		return sum, err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return sum, err
	}
	if err := out.Close(); err != nil {
		return sum, err
	}
	if err := publish(targetDir, staged, final); err != nil {
		return sum, err
	}
	sum.Path = filepath.Join(targetDir, final)
	return sum, nil
}

type writer interface {
	Dir(name string, info fs.FileInfo) error
	File(name string, info fs.FileInfo, r io.Reader) error
	Link(name string, info fs.FileInfo, target string) error
	Close() error
}

func addTree(ctx context.Context, w writer, src, name string, sum *Summary) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		member := path.Join(name, filepath.ToSlash(rel))
		if rel == "." {
			member = name
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			sum.Folders++
			return w.Dir(member, info)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			sum.Links++
			return w.Link(member, info, target)
		case d.Type().IsRegular():
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			sum.Files++
			sum.Bytes += info.Size()
			return w.File(member, info, f)
		default:
			sum.Skipped++
			return nil
		}
	})
}

type zipWriter struct{ zw *zip.Writer }

var stored = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".mp4": true,
	".mkv": true, ".webm": true, ".mov": true, ".mp3": true, ".m4a": true, ".aac": true, ".ogg": true, ".opus": true,
	".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".7z": true, ".rar": true, ".apk": true, ".zst": true}

func (z *zipWriter) header(name string, info fs.FileInfo) *zip.FileHeader {
	h, _ := zip.FileInfoHeader(info)
	h.Name = name
	return h
}

func (z *zipWriter) Dir(name string, info fs.FileInfo) error {
	h := z.header(name+"/", info)
	h.Method = zip.Store
	_, err := z.zw.CreateHeader(h)
	return err
}

func (z *zipWriter) File(name string, info fs.FileInfo, r io.Reader) error {
	h := z.header(name, info)
	h.Method = zip.Deflate
	if stored[strings.ToLower(filepath.Ext(name))] {
		// Already compressed media gains nothing from Deflate.
		h.Method = zip.Store
	}
	out, err := z.zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	return err
}

func (z *zipWriter) Link(name string, info fs.FileInfo, target string) error {
	h := z.header(name, info)
	h.Method = zip.Store
	out, err := z.zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, target)
	return err
}

func (z *zipWriter) Close() error { return z.zw.Close() }

type tarWriter struct {
	tw *tar.Writer
	gz *gzip.Writer
}

func (t *tarWriter) header(name string, info fs.FileInfo, link string) (*tar.Header, error) {
	h, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return nil, err
	}
	h.Name = name
	h.Uname, h.Gname = "", ""
	h.Format = tar.FormatPAX
	return h, nil
}

func (t *tarWriter) Dir(name string, info fs.FileInfo) error {
	h, err := t.header(name+"/", info, "")
	if err != nil {
		return err
	}
	return t.tw.WriteHeader(h)
}

func (t *tarWriter) File(name string, info fs.FileInfo, r io.Reader) error {
	h, err := t.header(name, info, "")
	if err != nil {
		return err
	}
	if err := t.tw.WriteHeader(h); err != nil {
		return err
	}
	n, err := io.Copy(t.tw, io.LimitReader(r, info.Size()))
	if err == nil && n != info.Size() {
		err = fmt.Errorf("%s changed while it was being archived", name)
	}
	return err
}

func (t *tarWriter) Link(name string, info fs.FileInfo, target string) error {
	h, err := t.header(name, info, target)
	if err != nil {
		return err
	}
	return t.tw.WriteHeader(h)
}

func (t *tarWriter) Close() error {
	if err := t.tw.Close(); err != nil {
		return err
	}
	if t.gz != nil {
		return t.gz.Close()
	}
	return nil
}
