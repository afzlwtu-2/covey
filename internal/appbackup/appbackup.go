// Package appbackup writes and restores an encrypted copy of the app's own
// data: device identity, pairings, access rules, SSH logins, settings, vault
// list and password vaults, shares, sync setup and private network state. It
// lets an owner reinstall the app, or move to a new package name, without
// pairing every device again.
//
// The archive is a tar stream (manifest, files, XXH64 of the file contents)
// compressed with gzip and sealed in 1 MiB AES-256-GCM chunks under a key
// derived from the owner's passphrase with scrypt. Restore verifies all of
// it in a staging folder before anything current is moved aside.
package appbackup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

const (
	FormatVersion = 1
	// PrefsFile carries the Android app's settings; the app writes it before a
	// backup and applies and deletes it after a restore.
	PrefsFile      = "app-prefs.json"
	snapshotPrefix = ".backup-snapshot-"
	stagePrefix    = ".restore-stage-"
	PreRestorePref = ".pre-restore-"
	maxManifest    = 64 << 10
)

var (
	ErrOtherDevice = errors.New("this backup was made on another device")
	ErrNotBackup   = errors.New("this file is not a Covey data backup")
)

// Manifest describes a backup.
type Manifest struct {
	Version    int    `json:"version"`
	CreatedUTC string `json:"created_utc"`
	AppVersion string `json:"app_version"`
	Platform   string `json:"platform"`
	State      string `json:"state"`
	Device     string `json:"device,omitempty"`
	Received   bool   `json:"received_files"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
}

// Options select what a backup contains.
type Options struct {
	// IncludeReceived adds received and deleted files (downloads, Quick
	// Share inbox, Recycle Bin), which can be large.
	IncludeReceived bool
	// DeviceMarker identifies this device installation family (Android ID,
	// Linux machine ID). Only a hash is stored.
	DeviceMarker string
	AppVersion   string
	Platform     string
	// Snapshot writes a consistent copy of state.db to the given path.
	Snapshot func(path string) error
}

// Report describes a written backup.
type Report struct {
	XXH64 string `json:"xxh64"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// receivedNames are user files that are only backed up on request.
var receivedNames = map[string]bool{"downloads": true, "shared-files": true, "recycle-bin": true}

// excluded reports state entries that never belong in a backup: runtime
// locks, sockets and status, logs, binaries and the live database files.
func excluded(rel string, isDir bool) bool {
	base := filepath.Base(rel)
	top := strings.SplitN(rel, "/", 2)[0]
	if strings.HasPrefix(top, ".") && (strings.HasPrefix(top, snapshotPrefix) || strings.HasPrefix(top, stagePrefix) || strings.HasPrefix(top, PreRestorePref)) {
		return true
	}
	switch top {
	case "state.db", "state.db-wal", "state.db-shm", "bin", "app", "hotbin", "pt",
		"agent-status.json", "debug-trace.jsonl", "update-offers.json", "prev_wifi.json",
		"public-share-status.json", "media-serve.json":
		return true
	}
	if strings.HasPrefix(top, "bin-backup-") || strings.HasPrefix(top, "tmp") {
		return true
	}
	if !isDir && (strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".sock") || strings.HasSuffix(base, ".pid") || strings.HasSuffix(base, "-status.json")) {
		return true
	}
	return false
}

func deviceHash(marker string) string {
	if marker == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("covey-device:" + marker))
	return hex.EncodeToString(sum[:12])
}

type entry struct {
	rel  string
	info fs.FileInfo
}

func collect(state string, opts Options) ([]entry, error) {
	var out []entry
	err := filepath.WalkDir(state, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == state {
				return err
			}
			return nil
		}
		if path == state {
			return nil
		}
		rel, _ := filepath.Rel(state, path)
		rel = filepath.ToSlash(rel)
		if excluded(rel, d.IsDir()) || (!opts.IncludeReceived && receivedNames[strings.SplitN(rel, "/", 2)[0]]) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		out = append(out, entry{rel, info})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, err
}

// Create writes an encrypted backup of state to out.
func Create(state string, out io.Writer, passphrase string, opts Options) (Report, error) {
	state = filepath.Clean(state)
	if opts.Snapshot == nil {
		return Report{}, errors.New("a database snapshot is required")
	}
	snap, err := os.CreateTemp(state, snapshotPrefix+"*.db")
	if err != nil {
		return Report{}, err
	}
	snapPath := snap.Name()
	snap.Close()
	os.Remove(snapPath) // VACUUM INTO needs a missing target.
	defer os.Remove(snapPath)
	if err := opts.Snapshot(snapPath); err != nil {
		return Report{}, fmt.Errorf("could not snapshot the database: %w", err)
	}
	entries, err := collect(state, opts)
	if err != nil {
		return Report{}, err
	}
	snapInfo, err := os.Stat(snapPath)
	if err != nil {
		return Report{}, err
	}
	manifest := Manifest{
		Version: FormatVersion, CreatedUTC: time.Now().UTC().Format(time.RFC3339),
		AppVersion: opts.AppVersion, Platform: opts.Platform, State: state,
		Device: deviceHash(opts.DeviceMarker), Received: opts.IncludeReceived,
	}
	for _, e := range entries {
		if !e.info.IsDir() {
			manifest.Files++
			manifest.Bytes += e.info.Size()
		}
	}
	manifest.Files++
	manifest.Bytes += snapInfo.Size()

	counted := &countingWriter{w: out, h: xxhash.New()}
	sealed, err := newSealWriter(counted, passphrase)
	if err != nil {
		return Report{}, err
	}
	zw := gzip.NewWriter(sealed)
	tw := tar.NewWriter(zw)
	raw, _ := json.Marshal(manifest)
	if err := writeFile(tw, "manifest.json", 0o600, time.Now(), strings.NewReader(string(raw)), int64(len(raw))); err != nil {
		return Report{}, err
	}
	content := xxhash.New()
	addFile := func(name, path string, info fs.FileInfo) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeFile(tw, name, info.Mode().Perm(), info.ModTime(), io.TeeReader(f, content), info.Size())
	}
	if err := addFile("state/state.db", snapPath, snapInfo); err != nil {
		return Report{}, err
	}
	for _, e := range entries {
		name := "state/" + e.rel
		if e.info.IsDir() {
			if err := tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: int64(e.info.Mode().Perm()), ModTime: e.info.ModTime()}); err != nil {
				return Report{}, err
			}
			continue
		}
		if err := addFile(name, filepath.Join(state, e.rel), e.info); err != nil {
			return Report{}, fmt.Errorf("%s: %w", e.rel, err)
		}
	}
	sum := fmt.Sprintf("%016x", content.Sum64())
	if err := writeFile(tw, "content.xxh64", 0o600, time.Now(), strings.NewReader(sum), int64(len(sum))); err != nil {
		return Report{}, err
	}
	if err := errors.Join(tw.Close(), zw.Close(), sealed.Close()); err != nil {
		return Report{}, err
	}
	return Report{XXH64: fmt.Sprintf("%016x", counted.h.Sum64()), Files: manifest.Files, Bytes: manifest.Bytes}, nil
}

func writeFile(tw *tar.Writer, name string, mode fs.FileMode, mod time.Time, r io.Reader, size int64) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: int64(mode), Size: size, ModTime: mod}); err != nil {
		return err
	}
	n, err := io.Copy(tw, r)
	if err == nil && n != size {
		err = errors.New("file changed while it was backed up")
	}
	return err
}

type countingWriter struct {
	w io.Writer
	h *xxhash.Digest
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.h.Write(p[:n])
	return n, err
}

// RestoreOptions control a restore.
type RestoreOptions struct {
	DeviceMarker string
	// AllowOtherDevice restores a backup made on another device, which gives
	// this device that device's identity.
	AllowOtherDevice bool
	// Rewrite updates paths of other databases restored with the state.
	Rewrite func(dbPath string, pairs [][2]string) (int, error)
}

// RestoreReport describes a completed restore.
type RestoreReport struct {
	Manifest   Manifest `json:"manifest"`
	PreRestore string   `json:"pre_restore"`
	Rewritten  int      `json:"rewritten"`
	Prefs      bool     `json:"prefs"`
}

// Inspect reads only the manifest, for showing what a backup holds.
func Inspect(in io.Reader, passphrase string) (Manifest, error) {
	tr, closeAll, err := openArchive(in, passphrase)
	if err != nil {
		return Manifest{}, err
	}
	defer closeAll()
	return readManifest(tr)
}

func openArchive(in io.Reader, passphrase string) (*tar.Reader, func(), error) {
	opened, err := newOpenReader(in, passphrase)
	if err != nil {
		return nil, nil, err
	}
	zr, err := gzip.NewReader(opened)
	if err != nil {
		if errors.Is(err, ErrWrongPassphrase) {
			return nil, nil, err
		}
		return nil, nil, ErrNotBackup
	}
	return tar.NewReader(zr), func() { zr.Close() }, nil
}

func readManifest(tr *tar.Reader) (Manifest, error) {
	var m Manifest
	h, err := tr.Next()
	if err != nil || h.Name != "manifest.json" || h.Size > maxManifest {
		return m, ErrNotBackup
	}
	if err := json.NewDecoder(io.LimitReader(tr, maxManifest)).Decode(&m); err != nil || m.Version != FormatVersion || !filepath.IsAbs(m.State) {
		return m, ErrNotBackup
	}
	return m, nil
}
