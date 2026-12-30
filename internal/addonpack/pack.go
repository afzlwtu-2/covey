// Package addonpack authenticates bounded, single-payload offline packages before atomic activation.
package addonpack

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"covey/internal/fileutil"
	"covey/protocol"
	"github.com/cespare/xxhash/v2"
)

// Publisher is linked into the trusted application, never provided by an imported package.
var Publisher string

const maxSize = 96 << 20

// MaxPacked bounds a package file.
const MaxPacked = 64 << 20

// Extension names a signed package file.
const Extension = ".coveypack"
const magic = "CoveyPack1\n"

type Manifest struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Bytes   int    `json:"bytes"`
	XXH64   string `json:"xxh64"`
	// MinCore is the oldest Covey that can use the package ("" for any).
	MinCore string `json:"min_core,omitempty"`
}

// roles are the payloads Covey knows how to use, by target. Nothing else can be installed.
var roles = map[string]elf.Machine{
	"linux-x86_64-core": elf.EM_X86_64, "linux-aarch64-core": elf.EM_AARCH64,
	"linux-x86_64-sync": elf.EM_X86_64, "linux-aarch64-sync": elf.EM_AARCH64,
	"android-x86_64-sync": elf.EM_X86_64, "android-aarch64-sync": elf.EM_AARCH64,
}

// Local is the package ID of kind ("core" or "sync") for the device this runs on.
func Local(kind string) string { return target() + "-" + kind }

func target() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	return runtime.GOOS + "-" + arch
}

// Older reports whether Covey version a is older than b; development builds never are.
func Older(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		m, e1 := strconv.Atoi(x[i])
		n, e2 := strconv.Atoi(y[i])
		if e1 != nil || e2 != nil {
			return false
		}
		if m != n {
			return m < n
		}
	}
	return false
}

func valid(m Manifest, raw []byte) error {
	arch, known := roles[m.ID]
	if !known || len(m.Version) == 0 || len(m.Version) > 80 || strings.ContainsAny(m.Version, "/\\\x00\r\n") || len(raw) == 0 || len(raw) > maxSize || m.Bytes != len(raw) || fmt.Sprintf("%016x", xxhash.Sum64(raw)) != m.XXH64 {
		return errors.New("invalid package metadata or content")
	}
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil || f.Machine != arch || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
		return errors.New("package has the wrong executable format")
	}
	return nil
}

// Sign builds a package: magic, header length, JSON header, gzip payload and an Ed25519 signature over all of it.
func Sign(id, version, minCore string, raw []byte, key ed25519.PrivateKey) ([]byte, error) {
	m := Manifest{ID: id, Version: version, Bytes: len(raw), XXH64: fmt.Sprintf("%016x", xxhash.Sum64(raw)), MinCore: minCore}
	if err := valid(m, raw); err != nil {
		return nil, err
	}
	b := new(bytes.Buffer)
	b.WriteString(magic)
	header, _ := json.Marshal(m)
	binary.Write(b, binary.BigEndian, uint32(len(header)))
	b.Write(header)
	z := gzip.NewWriter(b)
	if _, err := z.Write(raw); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if b.Len()+ed25519.SignatureSize > MaxPacked {
		return nil, errors.New("package exceeds 64 MiB")
	}
	return append(b.Bytes(), ed25519.Sign(key, b.Bytes())...), nil
}

// Verify authenticates a package before its payload is unpacked or used.
func Verify(data []byte, publisher string) (Manifest, []byte, error) {
	var m Manifest
	key, err := hex.DecodeString(publisher)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return m, nil, errors.New("this build has no package signing key")
	}
	n := len(data) - ed25519.SignatureSize
	if n < len(magic)+4 || len(data) > MaxPacked || !bytes.HasPrefix(data, []byte(magic)) || !ed25519.Verify(key, data[:n], data[n:]) {
		return m, nil, errors.New("package signature is invalid for this build")
	}
	offset := len(magic) + 4
	size := int(binary.BigEndian.Uint32(data[len(magic):offset]))
	if size < 1 || size > 4096 || offset+size > n || json.Unmarshal(data[offset:offset+size], &m) != nil || m.Bytes <= 0 || m.Bytes > maxSize {
		return m, nil, errors.New("invalid package header")
	}
	z, err := gzip.NewReader(bytes.NewReader(data[offset+size : n]))
	if err != nil {
		return m, nil, err
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, int64(m.Bytes)+1))
	if err != nil {
		return m, nil, err
	}
	if err = valid(m, raw); err != nil {
		return m, nil, err
	}
	return m, raw, nil
}

type Entry struct {
	Manifest
	Path     string `json:"path"`
	Previous string `json:"previous,omitempty"`
}
type Store struct{ State, Publisher string }

func (s Store) dir() string { return filepath.Join(s.State, "addons-v1") }
func (s Store) load() (map[string]Entry, error) {
	entries := map[string]Entry{}
	data, err := os.ReadFile(filepath.Join(s.dir(), "active.json"))
	if errors.Is(err, os.ErrNotExist) {
		return entries, nil
	}
	if err != nil || json.Unmarshal(data, &entries) != nil || entries == nil {
		return nil, errors.New("could not read installed packages")
	}
	for id, e := range entries {
		if _, ok := roles[id]; !ok || id != e.ID || e.Path != s.path(id, e.XXH64) || !validSum(e.XXH64) || e.Previous != "" && !validSum(e.Previous) {
			return nil, errors.New("invalid package record")
		}
	}
	return entries, nil
}
func validSum(sum string) bool                  { _, err := hex.DecodeString(sum); return err == nil && len(sum) == 16 }
func (s Store) path(id, sum string) string      { return filepath.Join(s.dir(), id+"-"+sum) }
func (s Store) List() (map[string]Entry, error) { return s.load() }
func readPack(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > MaxPacked {
		return nil, errors.New("select a package file up to 64 MiB")
	}
	return io.ReadAll(io.LimitReader(f, MaxPacked+1))
}
func (s Store) Change(action, arg string) (map[string]Entry, error) {
	dir := s.dir()
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return nil, errors.New("package storage must be private")
	}
	lock, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	entries, err := s.load()
	if err != nil {
		return nil, err
	}
	old := entries[arg]
	var obsolete []string
	if action == "remove" {
		if old.ID == "" {
			return nil, errors.New("package is not installed")
		}
		delete(entries, arg)
		obsolete = append(obsolete, old.Path)
		if old.Previous != "" {
			obsolete = append(obsolete, s.path(arg, old.Previous))
		}
	} else {
		path := arg
		switch action {
		case "rollback":
			if old.Previous == "" {
				return nil, errors.New("no previous package")
			}
			path = s.path(arg, old.Previous) + ".pack"
		case "install":
		default:
			return nil, errors.New("choose install, remove or rollback")
		}
		packed, err := readPack(path)
		if err != nil {
			return nil, err
		}
		m, raw, err := Verify(packed, s.Publisher)
		if err != nil {
			return nil, err
		}
		if Older(protocol.AppVersion, m.MinCore) {
			return nil, fmt.Errorf("this package needs Covey %s or newer", m.MinCore)
		}
		if action == "rollback" && (m.ID != arg || m.XXH64 != old.Previous) {
			return nil, errors.New("rollback package changed")
		}
		old = entries[m.ID]
		target := s.path(m.ID, m.XXH64)
		if old.Path == target {
			if _, err = s.Resolve(m.ID); err == nil {
				return entries, nil
			}
			old.XXH64 = old.Previous // repairing: keep the earlier version for rollback
		}
		// Until active.json names them these files are unused; a failure removes them again.
		discard := func(cause error) (map[string]Entry, error) {
			if m.XXH64 != old.Previous {
				os.Remove(target)
				os.Remove(target + ".pack")
			}
			return nil, cause
		}
		if err = fileutil.WriteAtomicSyncDir(target+".pack", packed, 0600); err != nil {
			return discard(err)
		}
		if err = fileutil.WriteAtomicSyncDir(target, raw, 0700); err != nil {
			return discard(err)
		}
		if err = probe(m.ID, target); err != nil {
			return discard(err)
		}
		entries[m.ID] = Entry{m, target, old.XXH64}
		if old.Previous != "" && old.Previous != m.XXH64 {
			obsolete = append(obsolete, s.path(m.ID, old.Previous))
		}
	}
	content, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	if err = fileutil.WriteAtomicSyncDir(filepath.Join(dir, "active.json"), content, 0600); err != nil {
		return nil, err
	}
	for _, path := range obsolete {
		for _, ext := range []string{"", ".pack"} {
			if err = os.Remove(path + ext); err != nil && !errors.Is(err, os.ErrNotExist) {
				return entries, errors.New("inactive package cleanup failed")
			}
		}
	}
	return entries, nil
}

// probe runs a package made for this device once, so an unusable one never becomes active.
func probe(id, path string) error {
	if !strings.HasPrefix(id, target()+"-") {
		return nil
	}
	arg := "--version"
	if strings.HasSuffix(id, "-core") {
		arg = "version"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, path, arg).Run(); err != nil {
		return errors.New("the package does not run on this device")
	}
	return nil
}

// Resolve returns an installed package's executable after checking its content. The signature
// was checked when it was installed; the private folder keeps other apps out since then.
func (s Store) Resolve(id string) (string, error) {
	entries, err := s.load()
	if err != nil {
		return "", err
	}
	e, ok := entries[id]
	if !ok {
		return "", os.ErrNotExist
	}
	info, err := os.Lstat(e.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(e.Bytes) || info.Mode().Perm() != 0700 {
		return "", errors.New("installed package is missing or unsafe, install it again")
	}
	file, err := os.Open(e.Path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := xxhash.New()
	if _, err = io.Copy(h, file); err != nil || fmt.Sprintf("%016x", h.Sum64()) != e.XXH64 {
		return "", errors.New("installed package is damaged, install it again")
	}
	return e.Path, nil
}

// Pack opens the signed file of an installed package, to export it or hand it to a paired
// device, which checks the signature itself.
func (s Store) Pack(id string) (*os.File, error) {
	entries, err := s.load()
	if err != nil {
		return nil, err
	}
	e, ok := entries[id]
	if !ok {
		return nil, os.ErrNotExist
	}
	return os.Open(e.Path + ".pack")
}

// Export writes the signed file into dir without replacing anything and returns its path.
func (s Store) Export(id, dir string) (string, error) {
	in, err := s.Pack(id)
	if err != nil {
		return "", err
	}
	defer in.Close()
	path := filepath.Join(dir, id+Extension)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}
