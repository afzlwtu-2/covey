// Package addonpack authenticates signed packages (programs, engines and the desktop app) from a file, a paired device or a download server before atomic activation.
package addonpack

import (
	"bytes"
	"cmp"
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
	"regexp"
	"runtime"
	"slices"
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

// maxSize bounds an unpacked program, maxTree an unpacked folder package.
const (
	maxSize = 96 << 20
	maxTree = 256 << 20
)

// MaxPacked bounds a package file.
const MaxPacked = 96 << 20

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
	// API is the protocol between Covey and an add-on's program (ProgramAPI when it was built).
	API int `json:"api,omitempty"`
	// Entry is the executable inside a folder package ("" for a single program).
	Entry string `json:"entry,omitempty"`
	Plugin
}

// Plugin describes a package Covey does not know by itself: what to call it and what it can do.
type Plugin struct {
	Name    string `json:"name,omitempty"`
	About   string `json:"about,omitempty"`
	Website string `json:"website,omitempty"`
	// Command: covey ID … runs it. Page: it serves a page. Background: it runs while installed.
	Command    bool `json:"command,omitempty"`
	Page       bool `json:"page,omitempty"`
	Background bool `json:"background,omitempty"`
	// Link: it carries connections between devices, so it also runs in the background.
	Link bool `json:"link,omitempty"`
}

// ProgramAPI is the protocol version between Covey and the programs of its add-ons. Raise it when
// either side would misunderstand the other; a program of another version must be updated first.
const ProgramAPI = 1

// PluginAPI is the version of the contract with plugins (docs/PLUGINS.md).
const PluginAPI = 1

// Payload kinds besides the add-ons' own programs.
const (
	KindCore      = "core"      // the bare Covey that SSH setup puts on a Linux computer or in Termux
	KindSyncthing = "syncthing" // the folder sync engine
	KindTailnet   = "tsnet"     // the Tailscale node Covey runs itself
	KindWireGuard = "wgnet"     // the WireGuard tunnel Covey runs itself
	KindGPU       = "gpu"       // the Intel GPU reading helper
	KindGUI       = "gui"       // the desktop app, a folder
)

// Programs are the add-ons that have their own program, by add-on ID.
var Programs = []string{"relay", "tailnet", "wireguard", "agents", "files", "sync", "vaults", "media", "public", "share", "monitor", "terminal",
	"desktop", "actions", "tray", "setup", "backup", "developer", "mcp"}

var arches = map[string]elf.Machine{"x86_64": elf.EM_X86_64, "aarch64": elf.EM_AARCH64}

// Split returns the target ("linux-x86_64") and kind of a package ID Covey knows how to use.
// Nothing else can be installed.
func Split(id string) (target, kind string, ok bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 3 || arches[parts[1]] == 0 {
		return "", "", false
	}
	target, kind = parts[0]+"-"+parts[1], parts[2]
	switch parts[0] {
	case "linux":
		ok = kind == KindCore || kind == KindSyncthing || kind == KindTailnet || kind == KindWireGuard ||
			kind == KindGUI || kind == KindGPU && parts[1] == "x86_64" || IsProgram(kind)
	case "android":
		ok = kind == KindCore && parts[1] == "aarch64" || kind == KindSyncthing || kind == KindTailnet || kind == KindWireGuard ||
			IsProgram(kind) && kind != "tray"
	default:
		return target, kind, false
	}
	return target, kind, ok || IsPlugin(kind)
}

// Reserved names cannot be used by plugins: Covey's own parts, commands and add-ons. The program
// that uses this package adds what it knows.
var Reserved = map[string]bool{KindCore: true, KindSyncthing: true, KindTailnet: true, KindWireGuard: true, KindGPU: true, KindGUI: true}

var pluginName = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)

// IsPlugin reports whether kind can be the name of a plugin, which is any plain name that Covey
// does not use itself.
func IsPlugin(kind string) bool {
	return pluginName.MatchString(kind) && !Reserved[kind] && !IsProgram(kind)
}

func validPlugin(m Manifest) bool {
	return m.API > 0 && m.Name != "" && plainText(m.Name, 40) && plainText(m.About, 200) && plainText(m.Website, 200) &&
		(m.Website == "" || strings.HasPrefix(m.Website, "https://")) && (m.Command || m.Page || m.Background || m.Link)
}

// IsProgram reports whether an add-on has its own program.
func IsProgram(kind string) bool { return slices.Contains(Programs, kind) }

// Local is the package ID of kind for the device this runs on.
func Local(kind string) string { return target() + "-" + kind }

// Target is the kind of device this runs on, such as linux-x86_64.
func Target() string { return target() }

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
	tgt, kind, known := Split(m.ID)
	limit := maxSize
	if kind == KindGUI {
		limit = maxTree
	}
	if !known || len(m.Version) == 0 || len(m.Version) > 80 || strings.ContainsAny(m.Version, "/\\\x00\r\n") || len(raw) == 0 || len(raw) > limit || m.Bytes != len(raw) || fmt.Sprintf("%016x", xxhash.Sum64(raw)) != m.XXH64 {
		return errors.New("invalid package metadata or content")
	}
	plugin := IsPlugin(kind)
	if (m.Entry != "") != (kind == KindGUI) || (m.API != 0) != (IsProgram(kind) || plugin) || plugin != (m.Plugin != Plugin{}) || plugin && !validPlugin(m) {
		return errors.New("invalid package metadata or content")
	}
	program := raw
	if m.Entry != "" {
		var err error
		if program, err = checkTree(raw, m.Entry); err != nil {
			return err
		}
	}
	_, arch, _ := strings.Cut(tgt, "-")
	f, err := elf.NewFile(bytes.NewReader(program))
	if err != nil || f.Machine != arches[arch] || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
		return errors.New("package has the wrong executable format")
	}
	return nil
}

// Sign builds a package: magic, header length, JSON header, gzip payload and an Ed25519 signature over all of it.
func Sign(id, version, minCore string, raw []byte, key ed25519.PrivateKey) ([]byte, error) {
	return SignPlugin(id, version, minCore, Plugin{}, raw, key)
}

// SignPlugin is Sign for a package that describes itself.
func SignPlugin(id, version, minCore string, p Plugin, raw []byte, key ed25519.PrivateKey) ([]byte, error) {
	m := Manifest{Plugin: p, ID: id, Version: version, Bytes: len(raw), XXH64: fmt.Sprintf("%016x", xxhash.Sum64(raw)), MinCore: minCore}
	if _, kind, _ := Split(id); kind == KindGUI {
		m.Entry = "covey"
	} else if IsProgram(kind) {
		m.API = ProgramAPI
	} else if IsPlugin(kind) {
		m.API = PluginAPI
	}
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
		return nil, errors.New("package exceeds 96 MiB")
	}
	return append(b.Bytes(), ed25519.Sign(key, b.Bytes())...), nil
}

// ReadManifest authenticates a whole package and returns what it says it is.
func ReadManifest(data []byte, publisher string) (Manifest, error) {
	m, _, err := authenticate(data, publisher)
	return m, err
}

var errSignature = errors.New("this package is not signed by Covey or by a repository you added")

func authenticate(data []byte, publisher string) (Manifest, []byte, error) {
	var m Manifest
	key, err := hex.DecodeString(publisher)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return m, nil, errNoPublisher
	}
	n := len(data) - ed25519.SignatureSize
	if n < len(magic)+4 || len(data) > MaxPacked || !bytes.HasPrefix(data, []byte(magic)) || !ed25519.Verify(key, data[:n], data[n:]) {
		return m, nil, errSignature
	}
	offset := len(magic) + 4
	size := int(binary.BigEndian.Uint32(data[len(magic):offset]))
	if size < 1 || size > 4096 || offset+size > n || json.Unmarshal(data[offset:offset+size], &m) != nil || m.Bytes <= 0 || m.Bytes > maxTree {
		return m, nil, errors.New("invalid package header")
	}
	return m, data[offset+size : n], nil
}

// Verify authenticates a package before its payload is unpacked or used.
func Verify(data []byte, publisher string) (Manifest, []byte, error) {
	m, packed, err := authenticate(data, publisher)
	if err != nil {
		return m, nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(packed))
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
	// Files is the total size of a folder package's files.
	Files int64 `json:"files,omitempty"`
	// Key signed it ("" is Covey's publisher).
	Key string `json:"key,omitempty"`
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
		if _, _, ok := Split(id); !ok || id != e.ID || !validSum(e.XXH64) || e.Previous != "" && !validSum(e.Previous) {
			return nil, errors.New("invalid package record")
		}
		// Never read from the record: Android reaches the same folder by two names, and a state
		// folder may have moved.
		e.Path = s.path(id, e.XXH64)
		entries[id] = e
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
		return nil, errors.New("select a package file up to 96 MiB")
	}
	return io.ReadAll(io.LimitReader(f, MaxPacked+1))
}

// lock makes the store's private folder and keeps other processes from changing it until unlock.
func (s Store) lock() (unlock func(), err error) {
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
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return func() { lock.Close() }, nil
}

// signer finds the trusted key that signed a package: Covey's publisher, a repository on the
// list, or for an installed package the key it came with.
func (s Store) signer(data []byte, also string) (Manifest, string, error) {
	keys := []string{s.Publisher, also}
	repos, err := s.Repos()
	if err != nil {
		return Manifest{}, "", err
	}
	for _, r := range repos {
		keys = append(keys, r.Key)
	}
	none := true
	for i, key := range keys {
		if key == "" || slices.Contains(keys[:i], key) {
			continue
		}
		none = false
		if m, err := ReadManifest(data, key); !errors.Is(err, errSignature) {
			return m, key, err
		}
	}
	if none {
		return Manifest{}, "", errNoPublisher
	}
	return Manifest{}, "", errSignature
}

func (s Store) Change(action, arg string) (map[string]Entry, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	entries, err := s.load()
	if err != nil {
		return nil, err
	}
	old := entries[arg]
	var obsolete []string
	if action == "remove" {
		if old.ID == "" {
			return nil, ErrNotInstalled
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
		m, key, err := s.signer(packed, old.Key)
		if err != nil {
			return nil, err
		}
		_, kind, _ := Split(m.ID)
		if key != s.Publisher && !IsPlugin(kind) {
			return nil, errors.New("only Covey's publisher can provide this part of Covey")
		}
		if key == s.Publisher {
			key = ""
		}
		if e, ok := entries[m.ID]; ok && IsPlugin(kind) && e.Key != key {
			return nil, fmt.Errorf("%s is already installed from another repository, remove it first", kind)
		}
		if IsPlugin(kind) && m.API > PluginAPI {
			return nil, errors.New("this plugin needs a newer Covey")
		}
		m, raw, err := Verify(packed, cmp.Or(key, s.Publisher))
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
			_, err = s.Resolve(m.ID)
			if err == nil && old.Manifest == m {
				return entries, nil
			}
			if err == nil { // the same program under a newer version: only its description changes
				if err = fileutil.WriteAtomicSyncDir(target+".pack", packed, 0600); err != nil {
					return nil, err
				}
				old.Manifest = m
				entries[m.ID] = old
				return entries, s.save(entries)
			}
			old.XXH64 = old.Previous // repairing: keep the earlier version for rollback
		}
		// Until active.json names them these files are unused; a failure removes them again.
		discard := func(cause error) (map[string]Entry, error) {
			if m.XXH64 != old.Previous {
				os.RemoveAll(target)
				os.Remove(target + ".pack")
			}
			return nil, cause
		}
		if err = fileutil.WriteAtomicSyncDir(target+".pack", packed, 0600); err != nil {
			return discard(err)
		}
		if m.Entry != "" {
			err = writeTree(target, raw)
		} else {
			err = fileutil.WriteAtomicSyncDir(target, raw, 0700)
		}
		if err != nil {
			return discard(err)
		}
		if err = probe(m.ID, target); err != nil {
			return discard(err)
		}
		entry := Entry{Manifest: m, Path: target, Previous: old.XXH64, Key: key}
		if m.Entry != "" {
			entry.Files = treeSize(raw)
		}
		entries[m.ID] = entry
		if old.Previous != "" && old.Previous != m.XXH64 {
			obsolete = append(obsolete, s.path(m.ID, old.Previous))
		}
	}
	if err = s.save(entries); err != nil {
		return nil, err
	}
	for _, path := range obsolete {
		for _, ext := range []string{"", ".pack"} {
			if err = os.RemoveAll(path + ext); err != nil {
				return entries, errors.New("inactive package cleanup failed")
			}
		}
	}
	return entries, nil
}

func (s Store) save(entries map[string]Entry) error {
	content, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return fileutil.WriteAtomicSyncDir(filepath.Join(s.dir(), "active.json"), content, 0600)
}

// probe runs a package made for this device once, so an unusable one never becomes active.
func probe(id, path string) error {
	if tgt, kind, _ := Split(id); tgt != target() || kind == KindGUI || kind == KindGPU {
		return nil // for another device, a window that only opens on a desktop, or a helper that needs its permission first
	}
	arg := "--version"
	if _, kind, _ := Split(id); kind == KindCore || IsProgram(kind) {
		arg = "version"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, path, arg).Run(); err != nil {
		return errors.New("the package does not run on this device")
	}
	return nil
}

// ErrNotInstalled answers a removal of a package that is not there.
var ErrNotInstalled = errors.New("package is not installed")

// ErrOutdated means a program was made for another Covey and must be updated before it runs.
var ErrOutdated = errors.New("this add-on was made for another version of Covey, update it")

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
	if IsProgram(id[strings.LastIndex(id, "-")+1:]) && e.API != ProgramAPI {
		return "", ErrOutdated
	}
	if e.Entry != "" {
		return resolveTree(e)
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
