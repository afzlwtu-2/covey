// Package hubstore is the Agent Hub's encrypted credential store: entry names readable with the device key alone, values sealed to a key that only the owner's PIN (with the device key) or recovery key opens, use leases for rotating tokens and RAM-only file leases.
package hubstore

import (
	"covey/internal/fileutil"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"
)

// Errors callers map to replies.
var (
	ErrNoStore  = errors.New("the credential store is not set up")
	ErrExists   = errors.New("the credential store is already set up")
	ErrLocked   = errors.New("the credential store is locked")
	ErrWrongPIN = errors.New("wrong PIN")
	ErrWrongKey = errors.New("wrong recovery key")
	ErrRecovery = errors.New("this device cannot open the store: unlock with the recovery key")
	ErrNotFound = errors.New("no such credential")
	ErrBadName  = errors.New("a credential name uses letters, digits and . _ - @ / : + only")
	ErrWeakPIN  = errors.New("the PIN needs at least 4 digits")
	ErrTooBig   = errors.New("a credential value is limited to 4 MiB")
	ErrBadKind  = errors.New("unknown credential kind")
	errCorrupt  = errors.New("the credential store is damaged")
)

// WaitError says how long to wait before the next PIN attempt.
type WaitError struct{ Until time.Time }

func (e *WaitError) Error() string {
	return fmt.Sprintf("too many wrong PINs: try again in %s", time.Until(e.Until).Round(time.Second))
}

// InUseError says another device holds a rotating credential's use lease.
type InUseError struct {
	Holder, HolderName string
	Until              time.Time
}

func (e *InUseError) Error() string {
	who := e.HolderName
	if who == "" {
		who = e.Holder
	}
	return fmt.Sprintf("in use on %s until %s", who, e.Until.UTC().Format("15:04Z"))
}

// Kinds of entries.
const (
	KindSSH      = "ssh"
	KindToken    = "token"
	KindPassword = "password"
	KindKey      = "key"
	KindEnv      = "env"
	KindKeystore = "keystore"
	KindURL      = "url"
	KindFile     = "file"
	KindNote     = "note"
)

// Kinds lists the kinds an entry may have.
var Kinds = []string{KindSSH, KindToken, KindPassword, KindKey, KindEnv, KindKeystore, KindURL, KindFile, KindNote}

// Entry describes a credential. Everything here is readable without the PIN on this device;
// the value is not.
type Entry struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Host     string   `json:"host,omitempty"`
	Port     string   `json:"port,omitempty"`
	User     string   `json:"user,omitempty"`
	URL      string   `json:"url,omitempty"`
	Note     string   `json:"note,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Rotating bool     `json:"rotating,omitempty"` // a token that refreshes: one device uses it at a time
	FileName string   `json:"file_name,omitempty"`
	Size     int      `json:"size"`
	Source   string   `json:"source,omitempty"` // where it was imported from
	Created  int64    `json:"created"`
	Updated  int64    `json:"updated"`
}

// Lease is a rotating credential's use lease.
type Lease struct {
	Name       string `json:"name"`
	Holder     string `json:"holder"` // device ID
	HolderName string `json:"holder_name,omitempty"`
	Chat       string `json:"chat,omitempty"`
	Until      int64  `json:"until"` // Unix ms
}

// Status is what the hub shows about the store.
type Status struct {
	Exists        bool   `json:"exists"`
	Unlocked      bool   `json:"unlocked"`                 // unlocked for everything on this device
	Until         int64  `json:"until,omitempty"`          // Unix ms; 0 while unlocked means until Lock
	Open          bool   `json:"open"`                     // the key is in memory (some chat or the device is unlocked)
	Chats         int    `json:"chats,omitempty"`          // chats unlocked one by one
	Terminals     int    `json:"terminals,omitempty"`      // terminals unlocked with covey secret shell
	NeedsRecovery bool   `json:"needs_recovery,omitempty"` // the device key does not open the store
	KeyPending    bool   `json:"key_pending,omitempty"`    // the app has not handed over the Keystore device key yet
	Failures      int    `json:"failures,omitempty"`
	RetryAt       int64  `json:"retry_at,omitempty"`
	Count         int    `json:"count"`
	Dir           string `json:"dir"`
}

type meta struct {
	V           int    `json:"v"`
	Pub         []byte `json:"pub"`
	Salt        []byte `json:"salt"`
	N           int    `json:"n"`
	PINWrap     []byte `json:"pin_wrap"`
	RecSalt     []byte `json:"rec_salt"`
	RecWrap     []byte `json:"rec_wrap"`
	IndexDev    []byte `json:"index_dev"`  // the index key under the device key
	IndexSeal   []byte `json:"index_seal"` // the index key sealed to Pub, for recovery on a new device
	Failures    int    `json:"failures,omitempty"`
	RetryAt     int64  `json:"retry_at,omitempty"`
	Created     int64  `json:"created"`
	SyncUpdated int64  `json:"sync_updated,omitempty"`
}

// Store is one device's credential store. Its methods are safe for concurrent use; one
// process (the Covey agent) owns the files.
type Store struct {
	dir, deviceKeyPath string
	// ScryptN is the PIN's scrypt cost (tests lower it).
	ScryptN int
	// KeySource, when set, supplies the device key instead of the key file (Android keeps it
	// in the Keystore; see HeldKey).
	KeySource func(create bool) ([]byte, error)
	now       func() time.Time

	lmu sync.Mutex // leases.json and activity.jsonl

	mu     sync.Mutex
	priv   *ecdh.PrivateKey     // set while open
	grants map[string]time.Time // "" = the whole device; zero time = until Lock
}

// Open returns the store in dir; the device key lives at deviceKeyPath.
func Open(dir, deviceKeyPath string) *Store {
	return &Store{dir: dir, deviceKeyPath: deviceKeyPath, ScryptN: 1 << 15, now: time.Now, grants: map[string]time.Time{}}
}

// Dir is where the store's files are.
func (s *Store) Dir() string { return s.dir }

func (s *Store) metaPath() string  { return filepath.Join(s.dir, "store.json") }
func (s *Store) indexPath() string { return filepath.Join(s.dir, "index.enc") }
func (s *Store) blobPath(id string) string {
	return filepath.Join(s.dir, "blobs", id+".enc")
}

// Exists reports whether the store was set up.
func (s *Store) Exists() bool {
	_, err := os.Stat(s.metaPath())
	return err == nil
}

func (s *Store) readMeta() (meta, error) {
	raw, err := os.ReadFile(s.metaPath())
	if errors.Is(err, os.ErrNotExist) {
		return meta{}, ErrNoStore
	}
	if err != nil {
		return meta{}, err
	}
	var m meta
	if json.Unmarshal(raw, &m) != nil || m.V != 1 || len(m.Pub) != 32 {
		return meta{}, errCorrupt
	}
	return m, nil
}

func (s *Store) writeMeta(m meta) error {
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	return writeAtomic(s.metaPath(), b)
}

// writeAtomic writes a 0600 file through a temporary file and a rename.
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fileutil.WriteAtomic(path, data, 0o600)
}

// deviceKey reads the device key, making one when create is set.
func (s *Store) deviceKey(create bool) ([]byte, error) {
	if s.KeySource != nil {
		return s.KeySource(create)
	}
	b, err := os.ReadFile(s.deviceKeyPath)
	if err == nil && len(b) == 32 {
		return b, nil
	}
	if !create {
		return nil, ErrRecovery
	}
	if err == nil {
		return nil, errors.New("the device key file is damaged: " + s.deviceKeyPath)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := randBytes(32)
	if err := os.MkdirAll(filepath.Dir(s.deviceKeyPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.deviceKeyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(key)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return key, err
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func derive(secret, salt []byte, info string) []byte {
	k, err := hkdf.Key(sha256.New, secret, salt, info, 32)
	if err != nil {
		panic(err)
	}
	return k
}

func seal(key, plain []byte, aad string) []byte {
	block, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(block)
	nonce := randBytes(g.NonceSize())
	return g.Seal(nonce, nonce, plain, []byte(aad))
}

func unseal(key, box []byte, aad string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(box) < g.NonceSize() {
		return nil, errCorrupt
	}
	return g.Open(nil, box[:g.NonceSize()], box[g.NonceSize():], []byte(aad))
}

// sealTo encrypts plain so only the store's private key opens it (no PIN needed to write).
func sealTo(pub []byte, plain []byte, id string) ([]byte, error) {
	pk, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(pk)
	if err != nil {
		return nil, err
	}
	ep := eph.PublicKey().Bytes()
	key := derive(shared, append(append([]byte{}, ep...), pub...), "covey-hub blob v1")
	return append(append([]byte("CHB1"), ep...), seal(key, plain, id)...), nil
}

func openSealed(priv *ecdh.PrivateKey, box []byte, id string) ([]byte, error) {
	if len(box) < 4+32 || string(box[:4]) != "CHB1" {
		return nil, errCorrupt
	}
	ep, err := ecdh.X25519().NewPublicKey(box[4:36])
	if err != nil {
		return nil, errCorrupt
	}
	shared, err := priv.ECDH(ep)
	if err != nil {
		return nil, err
	}
	key := derive(shared, append(append([]byte{}, box[4:36]...), priv.PublicKey().Bytes()...), "covey-hub blob v1")
	return unseal(key, box[36:], id)
}

func (s *Store) pinKey(m meta, pin string, dev []byte) ([]byte, error) {
	n := m.N
	if n == 0 {
		n = s.ScryptN
	}
	k, err := scrypt.Key([]byte(pin), m.Salt, n, 8, 1, 32)
	if err != nil {
		return nil, err
	}
	return derive(k, dev, "covey-hub pin v1"), nil
}

func recoveryKey(m meta, raw []byte) []byte { return derive(raw, m.RecSalt, "covey-hub recovery v1") }

var recEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// formatRecovery writes a recovery key as eight groups of four characters.
func formatRecovery(raw []byte) string {
	s := recEnc.EncodeToString(raw)
	var parts []string
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:min(i+4, len(s))])
	}
	return strings.Join(parts, "-")
}

func parseRecovery(key string) ([]byte, error) {
	// Base32 has no 0, 1 or 8: read them as the letters they look like.
	k := strings.NewReplacer("-", "", " ", "", "\n", "", "\t", "", "0", "O", "1", "I", "8", "B").Replace(strings.ToUpper(key))
	raw, err := recEnc.DecodeString(k)
	if err != nil || len(raw) != 20 {
		return nil, ErrWrongKey
	}
	return raw, nil
}

// CheckPIN reports whether a PIN is acceptable (at least four digits, like an Android PIN: it opens the store only with the device key, and wrong PINs back off).
func CheckPIN(pin string) error {
	if len(pin) < 4 || len(pin) > 32 {
		return ErrWeakPIN
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return ErrWeakPIN
		}
	}
	return nil
}

// Setup creates the store with a PIN and returns the recovery key, which is shown once.
func (s *Store) Setup(pin string) (string, error) {
	if err := CheckPIN(pin); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Exists() {
		return "", ErrExists
	}
	dev, err := s.deviceKey(true)
	if err != nil {
		return "", err
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	nowMS := s.now().UnixMilli()
	m := meta{V: 1, Pub: priv.PublicKey().Bytes(), Salt: randBytes(16), N: s.ScryptN, RecSalt: randBytes(16), Created: nowMS, SyncUpdated: nowMS}
	pk, err := s.pinKey(m, pin, dev)
	if err != nil {
		return "", err
	}
	m.PINWrap = seal(pk, priv.Bytes(), "pin")
	rec := randBytes(20)
	m.RecWrap = seal(recoveryKey(m, rec), priv.Bytes(), "recovery")
	ik := randBytes(32)
	m.IndexDev = seal(derive(dev, nil, "covey-hub device v1"), ik, "index")
	if m.IndexSeal, err = sealTo(m.Pub, ik, "index"); err != nil {
		return "", err
	}
	for _, d := range []string{"blobs", "inbox"} {
		if err := os.MkdirAll(filepath.Join(s.dir, d), 0o700); err != nil {
			return "", err
		}
	}
	_ = os.Chmod(s.dir, 0o700)
	if err := writeAtomic(s.indexPath(), seal(ik, []byte("[]"), "index")); err != nil {
		return "", err
	}
	if err := s.writeMeta(m); err != nil {
		return "", err
	}
	return formatRecovery(rec), nil
}

// indexKey opens the index key with the device key.
func (s *Store) indexKey(m meta) ([]byte, error) {
	dev, err := s.deviceKey(false)
	if err != nil {
		return nil, err
	}
	ik, err := unseal(derive(dev, nil, "covey-hub device v1"), m.IndexDev, "index")
	if err != nil {
		return nil, ErrRecovery
	}
	return ik, nil
}

func (s *Store) readIndex() ([]Entry, []byte, meta, error) {
	m, err := s.readMeta()
	if err != nil {
		return nil, nil, m, err
	}
	ik, err := s.indexKey(m)
	if err != nil {
		return nil, nil, m, err
	}
	box, err := os.ReadFile(s.indexPath())
	if err != nil {
		return nil, nil, m, err
	}
	plain, err := unseal(ik, box, "index")
	if err != nil {
		return nil, nil, m, errCorrupt
	}
	var list []Entry
	if err := json.Unmarshal(plain, &list); err != nil {
		return nil, nil, m, errCorrupt
	}
	return list, ik, m, nil
}

func (s *Store) writeIndex(ik []byte, list []Entry) error {
	sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return writeAtomic(s.indexPath(), seal(ik, b, "index"))
}

// pinDelay is the wait after a number of wrong PINs in a row.
func pinDelay(failures int) time.Duration {
	if failures < 3 {
		return 0
	}
	d := 30 * time.Second << min(failures-3, 7)
	return min(d, time.Hour)
}

// Unlock opens the store with the PIN and grants key until the given time (zero: until Lock).
// key "" unlocks the whole device; other keys name one chat.
func (s *Store) Unlock(pin, key string, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMeta()
	if err != nil {
		return err
	}
	now := s.now()
	if m.RetryAt > now.UnixMilli() {
		return &WaitError{Until: time.UnixMilli(m.RetryAt)}
	}
	if s.priv == nil {
		dev, err := s.deviceKey(false)
		if err != nil {
			return err
		}
		pk, err := s.pinKey(m, pin, dev)
		if err != nil {
			return err
		}
		raw, err := unseal(pk, m.PINWrap, "pin")
		if err != nil {
			m.Failures++
			if d := pinDelay(m.Failures); d > 0 {
				m.RetryAt = now.Add(d).UnixMilli()
			}
			_ = s.writeMeta(m)
			if m.RetryAt > now.UnixMilli() {
				return &WaitError{Until: time.UnixMilli(m.RetryAt)}
			}
			return ErrWrongPIN
		}
		priv, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil {
			return errCorrupt
		}
		s.priv = priv
	} else if err := s.verifyPINLocked(m, pin); err != nil {
		return err
	}
	if m.Failures != 0 || m.RetryAt != 0 {
		m.Failures, m.RetryAt = 0, 0
		_ = s.writeMeta(m)
	}
	s.grants[key] = until
	return nil
}

// verifyPINLocked checks a PIN while the key is already in memory (a chat asking for its own
// unlock must still know the PIN). Wrong PINs count the same way.
func (s *Store) verifyPINLocked(m meta, pin string) error {
	dev, err := s.deviceKey(false)
	if err != nil {
		return err
	}
	pk, err := s.pinKey(m, pin, dev)
	if err != nil {
		return err
	}
	if _, err := unseal(pk, m.PINWrap, "pin"); err != nil {
		now := s.now()
		m.Failures++
		if d := pinDelay(m.Failures); d > 0 {
			m.RetryAt = now.Add(d).UnixMilli()
		}
		_ = s.writeMeta(m)
		if m.RetryAt > now.UnixMilli() {
			return &WaitError{Until: time.UnixMilli(m.RetryAt)}
		}
		return ErrWrongPIN
	}
	return nil
}

// Recover opens the store with the recovery key, sets a new PIN for this device (making a
// device key when it has none) and grants key like Unlock.
func (s *Store) Recover(recovery, newPIN, key string, until time.Time) error {
	if err := CheckPIN(newPIN); err != nil {
		return err
	}
	raw, err := parseRecovery(recovery)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMeta()
	if err != nil {
		return err
	}
	pb, err := unseal(recoveryKey(m, raw), m.RecWrap, "recovery")
	if err != nil {
		return ErrWrongKey
	}
	priv, err := ecdh.X25519().NewPrivateKey(pb)
	if err != nil {
		return errCorrupt
	}
	ik, err := openSealed(priv, m.IndexSeal, "index")
	if err != nil {
		return errCorrupt
	}
	dev, err := s.deviceKey(false)
	if err != nil {
		// A new device (or a lost key): make one and wrap the index key for it.
		if dev, err = s.deviceKey(true); err != nil {
			return err
		}
	}
	m.IndexDev = seal(derive(dev, nil, "covey-hub device v1"), ik, "index")
	m.Salt = randBytes(16)
	m.N = s.ScryptN
	pk, err := s.pinKey(m, newPIN, dev)
	if err != nil {
		return err
	}
	m.PINWrap = seal(pk, priv.Bytes(), "pin")
	m.Failures, m.RetryAt = 0, 0
	if err := s.writeMeta(m); err != nil {
		return err
	}
	s.priv = priv
	s.grants[key] = until
	return nil
}

// ChangePIN replaces the PIN.
func (s *Store) ChangePIN(oldPIN, newPIN string) error {
	if err := CheckPIN(newPIN); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMeta()
	if err != nil {
		return err
	}
	if m.RetryAt > s.now().UnixMilli() {
		return &WaitError{Until: time.UnixMilli(m.RetryAt)}
	}
	if err := s.verifyPINLocked(m, oldPIN); err != nil {
		return err
	}
	dev, err := s.deviceKey(false)
	if err != nil {
		return err
	}
	pk, err := s.pinKey(m, oldPIN, dev)
	if err != nil {
		return err
	}
	raw, err := unseal(pk, m.PINWrap, "pin")
	if err != nil {
		return ErrWrongPIN
	}
	m.Salt, m.N = randBytes(16), s.ScryptN
	if pk, err = s.pinKey(m, newPIN, dev); err != nil {
		return err
	}
	m.PINWrap = seal(pk, raw, "pin")
	m.Failures, m.RetryAt = 0, 0
	return s.writeMeta(m)
}

// expireLocked drops grants that ran out and forgets the key when none is left.
func (s *Store) expireLocked() {
	now := s.now()
	for k, t := range s.grants {
		if !t.IsZero() && !now.Before(t) {
			delete(s.grants, k)
		}
	}
	if len(s.grants) == 0 {
		s.priv = nil
	}
}

// Expire drops grants that ran out (call it now and then).
func (s *Store) Expire() {
	s.mu.Lock()
	s.expireLocked()
	s.mu.Unlock()
}

// Allowed reports whether a read for key may go ahead: the whole device is unlocked, or key is.
func (s *Store) Allowed(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	if s.priv == nil {
		return false
	}
	_, all := s.grants[""]
	_, one := s.grants[key]
	return all || (key != "" && one)
}

// Granted reports whether key itself holds a grant (not counting the whole device).
func (s *Store) Granted(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	_, ok := s.grants[key]
	return ok && s.priv != nil
}

// GrantInfo reports whether key is currently allowed, which grant permits it ("chat",
// "terminal", or "device"), and when that grant expires (zero means until Lock or restart).
func (s *Store) GrantInfo(key string) (until time.Time, scope string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	if s.priv == nil {
		return time.Time{}, "", false
	}
	if key != "" {
		if t, has := s.grants[key]; has {
			if strings.HasPrefix(key, "chat:"+TerminalPrefix) || strings.HasPrefix(key, TerminalPrefix) {
				return t, "terminal", true
			}
			return t, "chat", true
		}
	}
	if t, has := s.grants[""]; has {
		return t, "device", true
	}
	return time.Time{}, "", false
}

// CopyGrant copies an active grant from one key to another (for example, across chat handoff).
func (s *Store) CopyGrant(from, to string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	if s.priv == nil {
		return false
	}
	t, ok := s.grants[from]
	if !ok {
		return false
	}
	s.grants[to] = t
	return true
}

// Rebind moves a grant to another key (a ticket from New chat to the chat it started).
func (s *Store) Rebind(from, to string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	_, ok := s.grants[from]
	if !ok || s.priv == nil {
		return false
	}
	delete(s.grants, from)
	s.grants[to] = time.Time{}
	return true
}

// Revoke ends one grant.
func (s *Store) Revoke(key string) {
	s.mu.Lock()
	delete(s.grants, key)
	s.expireLocked()
	s.mu.Unlock()
}

// RevokePrefix ends every grant whose key starts with prefix.
func (s *Store) RevokePrefix(prefix string) {
	s.mu.Lock()
	for k := range s.grants {
		if strings.HasPrefix(k, prefix) {
			delete(s.grants, k)
		}
	}
	s.expireLocked()
	s.mu.Unlock()
}

// Lock forgets the key and every grant.
func (s *Store) Lock() {
	s.mu.Lock()
	s.grants = map[string]time.Time{}
	s.priv = nil
	s.mu.Unlock()
}

// Status describes the store.
func (s *Store) Status() Status {
	st := Status{Dir: s.dir}
	m, err := s.readMeta()
	if err != nil {
		return st
	}
	st.Exists = true
	st.Failures, st.RetryAt = m.Failures, m.RetryAt
	if st.RetryAt <= s.now().UnixMilli() {
		st.RetryAt = 0
	}
	if list, _, _, err := s.readIndex(); err == nil {
		st.Count = len(list)
	} else if errors.Is(err, ErrRecovery) {
		st.NeedsRecovery = true
	} else if errors.Is(err, ErrKeyPending) {
		st.KeyPending = true
	}
	s.mu.Lock()
	s.expireLocked()
	st.Open = s.priv != nil
	if t, ok := s.grants[""]; ok {
		st.Unlocked = true
		if !t.IsZero() {
			st.Until = t.UnixMilli()
		}
	}
	for k := range s.grants {
		switch {
		case strings.HasPrefix(k, "chat:"+TerminalPrefix):
			st.Terminals++
		case k != "" && !strings.HasPrefix(k, "ticket:"):
			st.Chats++
		}
	}
	s.mu.Unlock()
	return st
}

// TerminalPrefix starts the grant a terminal gets from covey secret shell. It is used in place
// of a chat ID (COVEY_SECRET_GRANT), so the grant is "chat:term-…".
const TerminalPrefix = "term-"

var nameRE = regexp.MustCompile(`^[A-Za-z0-9._@:+/-]{1,200}$`)

// ValidName reports whether name may name an entry.
func ValidName(name string) bool {
	return nameRE.MatchString(name) && !strings.Contains(name, "..") && !strings.HasPrefix(name, "/") && !strings.HasSuffix(name, "/")
}

// List returns the entries (no PIN needed on this device).
func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, _, _, err := s.readIndex()
	return list, err
}

// Find returns one entry.
func (s *Store) Find(name string) (Entry, error) {
	list, err := s.List()
	if err != nil {
		return Entry{}, err
	}
	for _, e := range list {
		if e.Name == name {
			return e, nil
		}
	}
	return Entry{}, ErrNotFound
}

// Value decrypts an entry's value. Callers check Allowed first.
func (s *Store) Value(name string) (Entry, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	list, _, _, err := s.readIndex()
	if err != nil {
		return Entry{}, nil, err
	}
	for _, e := range list {
		if e.Name != name {
			continue
		}
		if s.priv == nil {
			return e, nil, ErrLocked
		}
		box, err := os.ReadFile(s.blobPath(e.ID))
		if err != nil {
			return e, nil, err
		}
		v, err := openSealed(s.priv, box, e.ID)
		if err != nil {
			return e, nil, errCorrupt
		}
		return e, v, nil
	}
	return Entry{}, nil, ErrNotFound
}

// MaxValue caps a value's size.
const MaxValue = 4 << 20

// Put adds an entry or replaces the one with its name; value nil keeps the old value when the
// entry exists. It needs no PIN: values are sealed to the store's public key.
func (s *Store) Put(e Entry, value []byte) (Entry, error) {
	if !ValidName(e.Name) {
		return Entry{}, ErrBadName
	}
	if len(value) > MaxValue {
		return Entry{}, ErrTooBig
	}
	if e.Kind == "" {
		e.Kind = KindToken
	}
	if !validKind(e.Kind) {
		return Entry{}, fmt.Errorf("%w %q", ErrBadKind, e.Kind)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, ik, m, err := s.readIndex()
	if err != nil {
		return Entry{}, err
	}
	now := s.now().UnixMilli()
	at := -1
	for i, old := range list {
		if old.Name == e.Name {
			at = i
			e.ID, e.Created = old.ID, old.Created
			if value == nil {
				e.Size = old.Size
			}
		}
	}
	if at < 0 {
		if value == nil {
			return Entry{}, ErrNotFound
		}
		e.ID, e.Created = hex.EncodeToString(randBytes(12)), now
	}
	e.Updated = now
	if value != nil {
		box, err := sealTo(m.Pub, value, e.ID)
		if err != nil {
			return Entry{}, err
		}
		if err := writeAtomic(s.blobPath(e.ID), box); err != nil {
			return Entry{}, err
		}
		e.Size = len(value)
	}
	if at < 0 {
		list = append(list, e)
	} else {
		list[at] = e
	}
	if err := s.writeIndex(ik, list); err != nil {
		return e, err
	}
	if now <= m.SyncUpdated {
		now = m.SyncUpdated + 1
	}
	m.SyncUpdated = now
	_ = s.writeMeta(m)
	return e, nil
}

func validKind(k string) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Delete removes an entry and its value.
func (s *Store) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, ik, m, err := s.readIndex()
	if err != nil {
		return err
	}
	for i, e := range list {
		if e.Name == name {
			list = append(list[:i], list[i+1:]...)
			if err := s.writeIndex(ik, list); err != nil {
				return err
			}
			_ = os.Remove(s.blobPath(e.ID))
			s.dropLease(name)
			now := s.now().UnixMilli()
			if now <= m.SyncUpdated {
				now = m.SyncUpdated + 1
			}
			m.SyncUpdated = now
			_ = s.writeMeta(m)
			return nil
		}
	}
	return ErrNotFound
}
