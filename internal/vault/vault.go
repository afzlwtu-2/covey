package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/cespare/xxhash/v2"
)

var (
	ErrExists   = errors.New("an item with that name already exists")
	ErrNotFound = errors.New("vault item not found")
)

// Vault is an unlocked vault folder. Every lookup stays inside the folder.
type Vault struct {
	root      *os.Root
	keys      *Keys
	threshold int
}

type Entry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}

// Create initializes an empty or missing folder as a new vault.
func Create(dir, passphrase string) error { return create(dir, passphrase, minPassphrase) }

func create(dir, passphrase string, minimum int) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return errors.New("choose an empty folder for the new vault")
	}
	raw := make([]byte, KeyLen)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	keys, err := NewKeys(raw)
	clear(raw)
	if err != nil {
		return err
	}
	defer keys.Wipe()
	masterkey, err := sealMasterkey(keys, passphrase, minimum)
	if err != nil {
		return err
	}
	config, err := signConfig(keys)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := writeNew(root, MasterkeyName, masterkey); err != nil {
		return err
	}
	if err := writeNew(root, ConfigName, config); err != nil {
		return err
	}
	v := &Vault{root: root, keys: keys, threshold: shorteningThreshold}
	return v.createContentDir("")
}

func writeNew(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// IsVault reports whether dir holds a vault configuration and masterkey.
func IsVault(dir string) bool {
	for _, name := range []string{ConfigName, MasterkeyName} {
		if info, err := os.Stat(dir + "/" + name); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Unlock derives the master keys from the passphrase and verifies the vault config.
func Unlock(dir, passphrase string) (*Keys, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := root.ReadFile(MasterkeyName)
	if err != nil {
		return nil, fmt.Errorf("not a vault: %w", err)
	}
	keys, err := openMasterkey(raw, passphrase)
	if err != nil {
		return nil, err
	}
	config, err := root.ReadFile(ConfigName)
	if err != nil {
		return nil, fmt.Errorf("not a vault: %w", err)
	}
	if _, err := verifyConfig(config, keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// ChangePassphrase rewraps the same master keys; vault contents are untouched.
func ChangePassphrase(dir, current, next string) error {
	return changePassphrase(dir, current, next, minPassphrase)
}

// changePassphrase replaces the masterkey file in one rename. It keeps no
// copy wrapped with the old passphrase: such a copy (synced with the vault)
// would keep opening the vault with the passphrase being retired.
func changePassphrase(dir, current, next string, minimum int) error {
	keys, err := Unlock(dir, current)
	if err != nil {
		return err
	}
	defer keys.Wipe()
	masterkey, err := sealMasterkey(keys, next, minimum)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".covey-masterkey-" + randomName()
	if err := writeNew(root, tmp, masterkey); err != nil {
		return err
	}
	if err := root.Rename(tmp, MasterkeyName); err != nil {
		root.Remove(tmp)
		return err
	}
	removeMasterkeyBackups(root)
	return nil
}

// removeMasterkeyBackups deletes masterkey backups (Covey's earlier
// masterkey.cryptomator.bkup and Cryptomator's masterkey.cryptomator.*.bkup),
// which hold the keys wrapped with an earlier passphrase.
func removeMasterkeyBackups(root *os.Root) {
	f, err := root.Open(".")
	if err != nil {
		return
	}
	names, _ := f.Readdirnames(-1)
	f.Close()
	for _, name := range names {
		if strings.HasPrefix(name, MasterkeyName+".") && strings.HasSuffix(name, ".bkup") {
			if info, err := root.Lstat(name); err == nil && info.Mode().IsRegular() {
				_ = root.Remove(name)
			}
		}
	}
}

// Open uses previously unlocked keys. It verifies the config signature again.
func Open(dir string, keys *Keys) (*Vault, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	config, err := root.ReadFile(ConfigName)
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("not a vault: %w", err)
	}
	claims, err := verifyConfig(config, keys)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &Vault{root: root, keys: keys, threshold: claims.ShorteningThreshold}, nil
}

func (v *Vault) Close() error { return v.root.Close() }

func randomName() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// splitPath validates a slash-separated cleartext path.
func splitPath(p string) ([]string, error) {
	p = strings.Trim(p, "/")
	if p == "" || p == "." {
		return nil, nil
	}
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if err := validName(part); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

func validName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || !utf8.ValidString(name) || len(name) > 255 {
		return fmt.Errorf("invalid vault item name %q", name)
	}
	return nil
}

type node struct {
	name      string // cleartext
	parentDir string // content directory of the parent
	parentID  string
	nodeName  string // .c9r or .c9s name inside parentDir
	long      bool
	kind      string // file | directory
	dirID     string
}

func (n node) payload() string {
	if n.long {
		return n.parentDir + "/" + n.nodeName + "/contents.c9r"
	}
	return n.parentDir + "/" + n.nodeName
}

func (n node) nodePath() string { return n.parentDir + "/" + n.nodeName }

func (v *Vault) nodeName(name, dirID string) (string, string, bool) {
	enc := v.keys.encryptName(name, dirID)
	if len(enc) > v.threshold {
		return shortName(enc), enc, true
	}
	return enc, enc, false
}

func (v *Vault) readDirID(nodeDir string) (string, error) {
	raw, err := v.root.ReadFile(nodeDir + "/dir.c9r")
	if err != nil {
		return "", err
	}
	// An empty ID is the vault root's: a folder claiming it would make the
	// root its own child, and removing that folder would empty the vault.
	if len(raw) == 0 || len(raw) > 64 || !utf8.Valid(raw) {
		return "", errAuth
	}
	return string(raw), nil
}

// classify reads a node in the parent content directory.
func (v *Vault) classify(parentDir, parentID, nodeName string) (node, error) {
	n := node{parentDir: parentDir, parentID: parentID, nodeName: nodeName}
	full := parentDir + "/" + nodeName
	info, err := v.root.Lstat(full)
	if err != nil {
		return n, err
	}
	enc := nodeName
	switch {
	case strings.HasSuffix(nodeName, ".c9s"):
		if !info.IsDir() {
			return n, errAuth
		}
		raw, err := v.root.ReadFile(full + "/name.c9s")
		if err != nil {
			return n, err
		}
		enc, n.long = string(bytes.TrimSpace(raw)), true
		if shortName(enc) != nodeName {
			return n, errAuth
		}
	case !strings.HasSuffix(nodeName, ".c9r") || nodeName == "dirid.c9r":
		return n, errAuth
	}
	if n.name, err = v.keys.decryptName(enc, parentID); err != nil {
		return n, err
	}
	switch {
	case !n.long && info.Mode().IsRegular():
		n.kind = "file"
	case info.IsDir():
		if id, err := v.readDirID(full); err == nil {
			n.kind, n.dirID = "directory", id
		} else if n.long {
			if st, err := v.root.Lstat(full + "/contents.c9r"); err == nil && st.Mode().IsRegular() {
				n.kind = "file"
			}
		}
	}
	if n.kind == "" {
		// Symbolic links (symlink.c9r) and unknown nodes are not exposed.
		return n, errAuth
	}
	return n, nil
}

func (v *Vault) lookup(parentID, name string) (node, error) {
	parentDir := v.keys.dirPath(parentID)
	nodeName, _, _ := v.nodeName(name, parentID)
	n, err := v.classify(parentDir, parentID, nodeName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return n, ErrNotFound
		}
		return n, err
	}
	return n, nil
}

// resolve walks a cleartext path. The vault root is a directory with ID "".
func (v *Vault) resolve(p string) (node, error) {
	parts, err := splitPath(p)
	if err != nil {
		return node{}, err
	}
	current := node{kind: "directory", dirID: ""}
	for _, part := range parts {
		if current.kind != "directory" {
			return node{}, ErrNotFound
		}
		if current, err = v.lookup(current.dirID, part); err != nil {
			return node{}, err
		}
	}
	return current, nil
}

func (v *Vault) resolveDir(p string) (string, error) {
	n, err := v.resolve(p)
	if err != nil {
		return "", err
	}
	if n.kind != "directory" {
		return "", errors.New("not a vault folder")
	}
	return n.dirID, nil
}

func cleanPath(p string) string { return "/" + strings.Trim(path.Clean("/"+p), "/") }

func (v *Vault) Stat(p string) (Entry, error) {
	n, err := v.resolve(p)
	if err != nil {
		return Entry{}, err
	}
	return v.entry(n, cleanPath(p))
}

func (v *Vault) entry(n node, p string) (Entry, error) {
	e := Entry{Name: n.name, Path: p, Kind: n.kind}
	if n.nodeName == "" {
		e.Name, e.Path = "", "/"
		return e, nil
	}
	info, err := v.root.Lstat(n.payload())
	if n.kind == "directory" {
		info, err = v.root.Lstat(n.nodePath())
	}
	if err != nil {
		return e, err
	}
	e.Modified = info.ModTime().UnixMilli()
	if n.kind == "file" {
		if e.Size, err = CleartextSize(info.Size()); err != nil {
			e.Size = 0
		}
	}
	return e, nil
}

// List returns decrypted entries; undecryptable or foreign files are skipped.
func (v *Vault) List(p string) ([]Entry, error) {
	dirID, err := v.resolveDir(p)
	if err != nil {
		return nil, err
	}
	contentDir := v.keys.dirPath(dirID)
	f, err := v.root.Open(contentDir)
	if err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return nil, err
	}
	base := cleanPath(p)
	entries := make([]Entry, 0, len(names))
	for _, name := range names {
		n, err := v.classify(contentDir, dirID, name)
		if err != nil {
			continue
		}
		e, err := v.entry(n, path.Join(base, n.name))
		if err == nil {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if (entries[i].Kind == "directory") != (entries[j].Kind == "directory") {
			return entries[i].Kind == "directory"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

func (v *Vault) createContentDir(dirID string) error {
	contentDir := v.keys.dirPath(dirID)
	if err := v.root.MkdirAll(contentDir, 0o700); err != nil {
		return err
	}
	// dirid.c9r lets recovery tools map a content directory back to its ID.
	var buf bytes.Buffer
	if _, err := v.keys.EncryptContent(&buf, strings.NewReader(dirID)); err != nil {
		return err
	}
	if err := writeNew(v.root, contentDir+"/dirid.c9r", buf.Bytes()); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func (v *Vault) parentOf(p string) (string, string, error) {
	parts, err := splitPath(p)
	if err != nil {
		return "", "", err
	}
	if len(parts) == 0 {
		return "", "", errors.New("the vault root cannot be changed")
	}
	dirID, err := v.resolveDir(strings.Join(parts[:len(parts)-1], "/"))
	return dirID, parts[len(parts)-1], err
}

func (v *Vault) ensureFree(parentID, name string) (string, string, bool, error) {
	nodeName, enc, long := v.nodeName(name, parentID)
	if _, err := v.root.Lstat(v.keys.dirPath(parentID) + "/" + nodeName); err == nil {
		return "", "", false, ErrExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", "", false, err
	}
	return nodeName, enc, long, nil
}

// Mkdir creates a folder whose parent already exists.
func (v *Vault) Mkdir(p string) error {
	parentID, name, err := v.parentOf(p)
	if err != nil {
		return err
	}
	nodeName, enc, long, err := v.ensureFree(parentID, name)
	if err != nil {
		return err
	}
	dirID := newUUID()
	if err := v.createContentDir(dirID); err != nil {
		return err
	}
	if err := v.publishDirNode(parentID, nodeName, enc, long, dirID); err != nil {
		// Nothing points at the new content directory yet.
		v.root.RemoveAll(v.keys.dirPath(dirID))
		return err
	}
	return nil
}

// publishDirNode builds the node under a temporary name and renames it into place.
func (v *Vault) publishDirNode(parentID, nodeName, enc string, long bool, dirID string) error {
	parentDir := v.keys.dirPath(parentID)
	tmp := parentDir + "/.covey-" + randomName()
	if err := v.root.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	if err := writeNew(v.root, tmp+"/dir.c9r", []byte(dirID)); err != nil {
		v.root.RemoveAll(tmp)
		return err
	}
	if long {
		if err := writeNew(v.root, tmp+"/name.c9s", []byte(enc)); err != nil {
			v.root.RemoveAll(tmp)
			return err
		}
	}
	return v.place(tmp, parentDir+"/"+nodeName)
}

// place renames a freshly built tmp node to final only if final is absent,
// discarding tmp on failure. Only use it for data this call created.
func (v *Vault) place(tmp, final string) error {
	if err := v.renameNoReplace(tmp, final); err != nil {
		v.root.RemoveAll(tmp)
		return err
	}
	return nil
}

// renameNoReplace leaves from untouched when final exists or the rename fails.
func (v *Vault) renameNoReplace(from, final string) error {
	return renameNoReplace(v.root, from, final)
}

// WriteFile encrypts src into a new file, verifies it by decrypting with an
// XXH64 comparison, and never replaces an existing item.
func (v *Vault) WriteFile(p string, src io.Reader) (int64, error) {
	parentID, name, err := v.parentOf(p)
	if err != nil {
		return 0, err
	}
	nodeName, enc, long, err := v.ensureFree(parentID, name)
	if err != nil {
		return 0, err
	}
	parentDir := v.keys.dirPath(parentID)
	tmp := parentDir + "/.covey-" + randomName()
	payload := tmp
	if long {
		if err := v.root.Mkdir(tmp, 0o700); err != nil {
			return 0, err
		}
		if err := writeNew(v.root, tmp+"/name.c9s", []byte(enc)); err != nil {
			v.root.RemoveAll(tmp)
			return 0, err
		}
		payload = tmp + "/contents.c9r"
	}
	f, err := v.root.OpenFile(payload, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		v.root.RemoveAll(tmp)
		return 0, err
	}
	sum := xxhash.New()
	n, err := v.keys.EncryptContent(f, io.TeeReader(src, sum))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = v.verify(payload, sum.Sum64(), n)
	}
	if err != nil {
		v.root.RemoveAll(tmp)
		return 0, err
	}
	return n, v.place(tmp, parentDir+"/"+nodeName)
}

func (v *Vault) verify(payload string, want uint64, size int64) error {
	f, err := v.root.Open(payload)
	if err != nil {
		return err
	}
	defer f.Close()
	sum := xxhash.New()
	n, err := v.keys.DecryptContent(sum, f)
	if err != nil {
		return err
	}
	if n != size || sum.Sum64() != want {
		return errors.New("vault write verification failed (XXH64 mismatch)")
	}
	return nil
}

// ReadFile decrypts a file to dst and returns the XXH64 of its plaintext.
func (v *Vault) ReadFile(p string, dst io.Writer) (int64, uint64, error) {
	n, err := v.resolve(p)
	if err != nil {
		return 0, 0, err
	}
	if n.kind != "file" {
		return 0, 0, errors.New("not a vault file")
	}
	f, err := v.root.Open(n.payload())
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	sum := xxhash.New()
	size, err := v.keys.DecryptContent(io.MultiWriter(dst, sum), f)
	return size, sum.Sum64(), err
}

// Remove deletes a file, or a folder with all of its contents.
func (v *Vault) Remove(p string) error {
	n, err := v.resolve(p)
	if err != nil {
		return err
	}
	if n.nodeName == "" {
		return errors.New("the vault root cannot be removed")
	}
	return v.removeNode(n, map[string]bool{n.parentID: true})
}

// removeNode deletes a node and, for a folder, its contents. seen holds the
// folder IDs on the way down, so a damaged vault whose folder points back at
// an ancestor cannot make the removal empty that ancestor.
func (v *Vault) removeNode(n node, seen map[string]bool) error {
	if n.kind == "directory" && !seen[n.dirID] {
		seen[n.dirID] = true
		contentDir := v.keys.dirPath(n.dirID)
		if f, err := v.root.Open(contentDir); err == nil {
			names, _ := f.Readdirnames(-1)
			f.Close()
			for _, name := range names {
				if child, err := v.classify(contentDir, n.dirID, name); err == nil {
					if err := v.removeNode(child, seen); err != nil {
						return err
					}
				}
			}
			if err := v.root.RemoveAll(contentDir); err != nil {
				return err
			}
		}
	}
	return v.root.RemoveAll(n.nodePath())
}

// Move renames an item and/or moves it into another folder. File contents are
// not re-encrypted because the content header is independent of the path.
func (v *Vault) Move(from, toDir, newName string) error {
	n, err := v.resolve(from)
	if err != nil {
		return err
	}
	if n.nodeName == "" {
		return errors.New("the vault root cannot be moved")
	}
	if newName == "" {
		newName = n.name
	}
	if err := validName(newName); err != nil {
		return err
	}
	if n.kind == "directory" {
		src, dst := cleanPath(from), cleanPath(toDir)
		if dst == src || strings.HasPrefix(dst+"/", src+"/") {
			return errors.New("a folder cannot be moved into itself")
		}
	}
	targetID, err := v.resolveDir(toDir)
	if err != nil {
		return err
	}
	if targetID == n.parentID && newName == n.name {
		return nil
	}
	nodeName, enc, long, err := v.ensureFree(targetID, newName)
	if err != nil {
		return err
	}
	targetDir := v.keys.dirPath(targetID)
	if n.kind == "directory" {
		return v.moveDirNode(n, targetDir+"/"+nodeName, enc, long)
	}
	if !long {
		if err := v.renameNoReplace(n.payload(), targetDir+"/"+nodeName); err != nil {
			return err
		}
	} else {
		tmp := targetDir + "/.covey-" + randomName()
		if err := v.root.Mkdir(tmp, 0o700); err != nil {
			return err
		}
		if err := writeNew(v.root, tmp+"/name.c9s", []byte(enc)); err != nil {
			v.root.RemoveAll(tmp)
			return err
		}
		if err := v.root.Rename(n.payload(), tmp+"/contents.c9r"); err != nil {
			v.root.RemoveAll(tmp)
			return err
		}
		if err := v.renameNoReplace(tmp, targetDir+"/"+nodeName); err != nil {
			// Put the content back under its original node before discarding tmp.
			if rerr := v.root.Rename(tmp+"/contents.c9r", n.payload()); rerr == nil {
				v.root.RemoveAll(tmp)
			}
			return err
		}
	}
	if n.long {
		return v.root.RemoveAll(n.nodePath())
	}
	return nil
}

// moveDirNode renames a folder node. The node keeps its folder ID, so at no
// point do two nodes share one content directory (removing either would
// remove both). Only a long name needs a temporary node to rewrite name.c9s.
func (v *Vault) moveDirNode(n node, final, enc string, long bool) error {
	if !n.long && !long {
		return v.renameNoReplace(n.nodePath(), final)
	}
	tmp := path.Dir(final) + "/.covey-" + randomName()
	if err := v.root.Rename(n.nodePath(), tmp); err != nil {
		return err
	}
	restore := func(err error) error {
		_ = v.root.Remove(tmp + "/name.c9s")
		if n.long {
			_ = writeNew(v.root, tmp+"/name.c9s", []byte(v.keys.encryptName(n.name, n.parentID)))
		}
		if rerr := v.root.Rename(tmp, n.nodePath()); rerr != nil {
			return errors.Join(err, fmt.Errorf("the folder is kept at %s: %w", tmp, rerr))
		}
		return err
	}
	if err := v.root.Remove(tmp + "/name.c9s"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return restore(err)
	}
	if long {
		if err := writeNew(v.root, tmp+"/name.c9s", []byte(enc)); err != nil {
			return restore(err)
		}
	}
	if err := v.renameNoReplace(tmp, final); err != nil {
		return restore(err)
	}
	return nil
}
