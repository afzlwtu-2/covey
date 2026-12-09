package appbackup

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

// Restore replaces this installation's app data with a backup. Everything is
// decrypted and verified in a staging folder first; then the current data is
// moved to a .pre-restore-<time> folder (the previous one is deleted) and the
// backup takes its place. The caller must stop the agent and its helpers
// first and restart the app afterwards.
func Restore(state string, in io.Reader, passphrase string, opts RestoreOptions) (RestoreReport, error) {
	state = filepath.Clean(state)
	var report RestoreReport
	tr, closeAll, err := openArchive(in, passphrase)
	if err != nil {
		return report, err
	}
	defer closeAll()
	manifest, err := readManifest(tr)
	if err != nil {
		return report, err
	}
	report.Manifest = manifest
	if manifest.Device != "" && opts.DeviceMarker != "" && manifest.Device != deviceHash(opts.DeviceMarker) && !opts.AllowOtherDevice {
		return report, ErrOtherDevice
	}
	stage, err := os.MkdirTemp(state, stagePrefix)
	if err != nil {
		return report, err
	}
	published := false
	defer func() {
		if !published {
			os.RemoveAll(stage)
		}
	}()
	if err := extract(tr, stage); err != nil {
		return report, err
	}
	if _, err := os.Stat(filepath.Join(stage, "state.db")); err != nil {
		return report, errors.New("the backup has no app database")
	}

	pairs := rewritePairs(manifest.State, state, manifest.Platform)
	if len(pairs) > 0 {
		n, err := rewriteFiles(stage, pairs)
		if err != nil {
			return report, err
		}
		report.Rewritten = n
		if opts.Rewrite != nil {
			m, err := opts.Rewrite(filepath.Join(stage, "state.db"), pairs)
			if err != nil {
				return report, fmt.Errorf("could not update paths in the database: %w", err)
			}
			report.Rewritten += m
		}
	}
	if _, err := os.Stat(filepath.Join(stage, PrefsFile)); err == nil {
		report.Prefs = true
	}

	// Replace the current data. Older safety copies are removed first so
	// only the latest one remains.
	if old, err := filepath.Glob(filepath.Join(state, PreRestorePref+"*")); err == nil {
		for _, dir := range old {
			os.RemoveAll(dir)
		}
	}
	aside := filepath.Join(state, PreRestorePref+time.Now().UTC().Format("20060102T150405Z"))
	if err := os.Mkdir(aside, 0o700); err != nil {
		return report, err
	}
	current, err := os.ReadDir(state)
	if err != nil {
		return report, err
	}
	var moved []string
	rollback := func() {
		for _, name := range moved {
			// Undo: put the current entry back where it was.
			os.RemoveAll(filepath.Join(state, name))
			os.Rename(filepath.Join(aside, name), filepath.Join(state, name))
		}
	}
	for _, e := range current {
		name := e.Name()
		if name == filepath.Base(stage) || name == filepath.Base(aside) {
			continue
		}
		// The live database files always move: an old WAL must never be
		// applied to the restored database.
		isDB := name == "state.db" || name == "state.db-wal" || name == "state.db-shm"
		if !isDB && excluded(name, e.IsDir()) {
			continue
		}
		if receivedNames[name] && !manifest.Received {
			continue
		}
		if err := os.Rename(filepath.Join(state, name), filepath.Join(aside, name)); err != nil {
			rollback()
			return report, err
		}
		moved = append(moved, name)
	}
	staged, err := os.ReadDir(stage)
	if err != nil {
		rollback()
		return report, err
	}
	var placed []string
	for _, e := range staged {
		if err := os.Rename(filepath.Join(stage, e.Name()), filepath.Join(state, e.Name())); err != nil {
			for _, name := range placed {
				os.RemoveAll(filepath.Join(state, name))
			}
			rollback()
			return report, err
		}
		placed = append(placed, e.Name())
	}
	published = true
	os.RemoveAll(stage)
	report.PreRestore = filepath.Base(aside)
	return report, nil
}

func extract(tr *tar.Reader, stage string) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	digest := xxhash.New()
	checksum := ""
	seen := map[string]bool{}
	type dirTime struct {
		name string
		mod  time.Time
	}
	var dirs []dirTime
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("the backup is damaged")
		}
		if checksum != "" {
			return errors.New("unexpected data after the backup checksum")
		}
		if h.Name == "content.xxh64" && h.Typeflag == tar.TypeReg && h.Size == 16 {
			raw, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			checksum = string(raw)
			continue
		}
		name, ok := strings.CutPrefix(h.Name, "state/")
		name = strings.TrimSuffix(name, "/")
		if !ok || name == "" || !fs.ValidPath(name) || strings.Contains(name, "\\") || seen[name] {
			return fmt.Errorf("unsafe path in backup: %q", h.Name)
		}
		seen[name] = true
		if top := strings.SplitN(name, "/", 2)[0]; top != "state.db" && excluded(name, h.Typeflag == tar.TypeDir) {
			return fmt.Errorf("unexpected entry in backup: %q", h.Name)
		}
		mode := fs.FileMode(h.Mode).Perm() & 0o700
		if dir := filepath.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, 0o700); err != nil {
				return err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
			dirs = append(dirs, dirTime{name, h.ModTime})
		case tar.TypeReg:
			f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, max(mode, 0o600))
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, io.TeeReader(tr, digest))
			if err := errors.Join(copyErr, f.Sync(), f.Close()); err != nil {
				return err
			}
			root.Chtimes(name, h.ModTime, h.ModTime)
		default:
			return fmt.Errorf("unsupported entry in backup: %q", h.Name)
		}
	}
	if checksum != fmt.Sprintf("%016x", digest.Sum64()) {
		return errors.New("the backup failed XXH64 verification")
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		root.Chtimes(dirs[i].name, dirs[i].mod, dirs[i].mod)
	}
	return nil
}

// rewritePairs lists path prefixes that changed between the backed-up and
// the current installation, for example after an Android package rename.
func rewritePairs(oldState, newState, platform string) [][2]string {
	oldState, newState = filepath.Clean(oldState), filepath.Clean(newState)
	if oldState == newState {
		return nil
	}
	pairs := [][2]string{{oldState + "/", newState + "/"}, {oldState + `"`, newState + `"`}}
	androidLayout := func(state string) bool {
		return strings.HasSuffix(state, "/files/covey")
	}
	if platform == "android" || (androidLayout(oldState) && androidLayout(newState)) {
		// Android state lives at <app data>/files/covey.
		pairs = append(pairs, AndroidRootPairs(filepath.Dir(filepath.Dir(oldState)), filepath.Dir(filepath.Dir(newState)))...)
	}
	return dedupe(pairs)
}

// AndroidRootPairs maps an old Android app data folder to a new one in all
// the spellings Android uses (/data/user/0/<pkg> and /data/data/<pkg>).
// Installs from before Covey became com.termux kept Termux below
// files/terminal; those paths move to Termux's own files/usr, files/home and
// cache, so they are listed first.
func AndroidRootPairs(oldRoot, newRoot string) [][2]string {
	oldRoot, newRoot = filepath.Clean(oldRoot), filepath.Clean(newRoot)
	if oldRoot == newRoot {
		return nil
	}
	oldPkg, newPkg := filepath.Base(oldRoot), filepath.Base(newRoot)
	type move struct{ root, target string }
	var moves []move
	for _, root := range []string{oldRoot, "/data/data/" + oldPkg, "/data/user/0/" + oldPkg} {
		target := strings.TrimSuffix(root, oldPkg) + newPkg
		if root == oldRoot {
			target = newRoot
		}
		moves = append(moves, move{root, target})
	}
	var pairs [][2]string
	for _, m := range moves {
		pairs = append(pairs,
			[2]string{m.root + "/files/terminal/files/", m.target + "/files/"},
			[2]string{m.root + "/files/terminal/cache/", m.target + "/cache/"},
			[2]string{m.root + `/files/terminal/cache"`, m.target + `/cache"`})
	}
	for _, m := range moves {
		if m.root != m.target {
			pairs = append(pairs, [2]string{m.root + "/", m.target + "/"}, [2]string{m.root + `"`, m.target + `"`})
		}
	}
	return dedupe(pairs)
}

// RewriteTextFiles replaces path prefixes in text files below dir.
func RewriteTextFiles(dir string, pairs [][2]string) (int, error) {
	if len(pairs) == 0 {
		return 0, nil
	}
	return rewriteFiles(dir, pairs)
}

func dedupe(pairs [][2]string) [][2]string {
	seen := map[string]bool{}
	out := pairs[:0]
	for _, p := range pairs {
		if !seen[p[0]] {
			seen[p[0]] = true
			out = append(out, p)
		}
	}
	return out
}

// rewriteFiles updates paths in small text files. Encrypted vault contents
// and the database are left alone; the database is handled separately.
func rewriteFiles(stage string, pairs [][2]string) (int, error) {
	changed := 0
	err := filepath.WalkDir(stage, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(stage, path)
		if d.IsDir() {
			if rel == "password-vaults" {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "state.db" || !d.Type().IsRegular() || strings.HasSuffix(rel, ".c9r") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 8<<20 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(raw[:min(len(raw), 8192)], 0) >= 0 {
			return nil
		}
		next := raw
		for _, p := range pairs {
			next = bytes.ReplaceAll(next, []byte(p[0]), []byte(p[1]))
		}
		if bytes.Equal(next, raw) {
			return nil
		}
		if err := os.WriteFile(path, next, info.Mode().Perm()); err != nil {
			return err
		}
		os.Chtimes(path, info.ModTime(), info.ModTime())
		changed++
		return nil
	})
	return changed, err
}
