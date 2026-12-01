package vault

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/sys/unix"
)

// Store holds password vaults. Opening needs only a password: the folder of
// each vault is named by a slow hash of its password, so the app never lists
// them and cannot tell how many exist without each password.
//
// A password that matches no vault opens an empty vault that is written to
// disk only when something is added to it. Opening costs the same two scrypt
// derivations whether or not the vault exists.
type Store struct {
	Dir string
}

const (
	storeSaltName = ".store"
	storeLockName = ".lock"
	storeSaltLen  = 32
	// PasswordIDPrefix marks vault IDs that belong to a Store.
	PasswordIDPrefix = "p-"
	nameLen          = 16
	// Password vaults accept short passwords such as a PIN-like phrase.
	minStorePassword = 4
)

var (
	ErrWeakPassword = fmt.Errorf("use a password of at least %d characters", minStorePassword)
	ErrPasswordUsed = errors.New("another vault already uses that password")
)

// IsPasswordID reports whether id names a password vault.
func IsPasswordID(id string) bool {
	name, ok := strings.CutPrefix(id, PasswordIDPrefix)
	if !ok || len(name) != 2*nameLen {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil && strings.ToLower(name) == name
}

// Path returns the folder of a password vault ID.
func (s Store) Path(id string) (string, error) {
	if !IsPasswordID(id) {
		return "", errors.New("vault not found")
	}
	return filepath.Join(s.Dir, strings.TrimPrefix(id, PasswordIDPrefix)), nil
}

func (s Store) salt() ([]byte, error) {
	salt, err := os.ReadFile(filepath.Join(s.Dir, storeSaltName))
	if err != nil {
		return nil, err
	}
	if len(salt) != storeSaltLen {
		return nil, errors.New("the password vault store is damaged")
	}
	return salt, nil
}

func (s Store) ensureSalt() ([]byte, error) {
	if salt, err := s.salt(); !errors.Is(err, fs.ErrNotExist) {
		return salt, err
	}
	salt := make([]byte, storeSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, storeSaltName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(salt); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	return salt, f.Close()
}

func folderName(passphrase string, salt []byte) (string, error) {
	key, err := scrypt.Key([]byte(passphrase), salt, scryptCost, scryptBlockSize, 1, nameLen)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(key), nil
}

// spend performs the derivation a real lookup would, so that a missing vault
// takes as long to open as an existing one.
func spend(passphrase string) {
	salt := make([]byte, storeSaltLen)
	_, _ = rand.Read(salt)
	_, _ = scrypt.Key([]byte(passphrase), salt, scryptCost, scryptBlockSize, 1, 32)
}

// Open returns the ID and keys of the vault for passphrase. When none
// exists, keys is nil and id is empty: the caller shows an empty vault and
// calls Materialize once the user adds something.
func (s Store) Open(passphrase string) (id string, keys *Keys, err error) {
	if len([]rune(passphrase)) < minStorePassword {
		return "", nil, ErrWeakPassword
	}
	salt, err := s.salt()
	if errors.Is(err, fs.ErrNotExist) {
		spend(passphrase)
		spend(passphrase)
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	name, err := folderName(passphrase, salt)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(s.Dir, name)
	if !IsVault(dir) {
		spend(passphrase)
		return "", nil, nil
	}
	keys, err = Unlock(dir, passphrase)
	if err != nil {
		return "", nil, err
	}
	return PasswordIDPrefix + name, keys, nil
}

func (s Store) lock() (func(), error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, storeLockName), os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		unix.Flock(int(f.Fd()), unix.LOCK_UN)
		f.Close()
	}, nil
}

// Materialize writes the vault for passphrase to disk if it does not exist
// yet and returns its ID and keys.
func (s Store) Materialize(passphrase string) (string, *Keys, error) {
	if len([]rune(passphrase)) < minStorePassword {
		return "", nil, ErrWeakPassword
	}
	unlock, err := s.lock()
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	salt, err := s.ensureSalt()
	if err != nil {
		return "", nil, err
	}
	name, err := folderName(passphrase, salt)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(s.Dir, name)
	if !IsVault(dir) {
		// Build the vault beside its final name and rename it into place,
		// so an interruption never leaves a half-made vault under the name.
		tmp, err := os.MkdirTemp(s.Dir, ".new-")
		if err != nil {
			return "", nil, err
		}
		defer os.RemoveAll(tmp)
		if err := create(tmp, passphrase, minStorePassword); err != nil {
			return "", nil, err
		}
		if err := os.Rename(tmp, dir); err != nil {
			return "", nil, fmt.Errorf("could not store the vault: %w", err)
		}
	}
	keys, err := Unlock(dir, passphrase)
	if err != nil {
		return "", nil, err
	}
	return PasswordIDPrefix + name, keys, nil
}

// ChangePassphrase rewraps the keys and moves the vault to the folder named
// by the new password. It returns the new ID.
func (s Store) ChangePassphrase(id, current, next string) (string, error) {
	if len([]rune(next)) < minStorePassword {
		return "", ErrWeakPassword
	}
	dir, err := s.Path(id)
	if err != nil {
		return "", err
	}
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	salt, err := s.salt()
	if err != nil {
		return "", err
	}
	name, err := folderName(next, salt)
	if err != nil {
		return "", err
	}
	target := filepath.Join(s.Dir, name)
	// No backup of the old masterkey: the old password must stop working.
	if target == dir {
		return id, changePassphrase(dir, current, next, minStorePassword, false)
	}
	if _, err := os.Lstat(target); err == nil {
		return "", ErrPasswordUsed
	}
	if err := changePassphrase(dir, current, next, minStorePassword, false); err != nil {
		return "", err
	}
	if err := os.Rename(dir, target); err != nil {
		// Keep the vault reachable under its old password.
		_ = changePassphrase(dir, next, current, minStorePassword, false)
		return "", err
	}
	return PasswordIDPrefix + name, nil
}

// Destroy permanently deletes a password vault after checking its keys.
func (s Store) Destroy(id string, keys *Keys) error {
	dir, err := s.Path(id)
	if err != nil {
		return err
	}
	v, err := Open(dir, keys)
	if err != nil {
		return err
	}
	v.Close()
	return os.RemoveAll(dir)
}
