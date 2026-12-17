// Recovery copies of managed seats are encrypted with a device-local key and bound to their storage path.
package agentchat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type seatRecoveryFile struct {
	Version int    `json:"covey_recovery"`
	Sealed  []byte `json:"sealed"`
}

func (m *Manager) recoveryCipher(create bool) (cipher.AEAD, error) {
	m.seatHub.mu.Lock()
	defer m.seatHub.mu.Unlock()
	path := filepath.Join(m.State, "agentchat", "seat-recovery.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		err = storeBorrowFile(path, key)
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid seat recovery key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (m *Manager) writeRecovery(path string, plain []byte) error {
	enc, err := m.recoveryCipher(true)
	if err != nil {
		return err
	}
	aad, err := filepath.Rel(m.State, path)
	if err != nil {
		return err
	}
	sealed := enc.Seal(nil, nil, plain, []byte(aad))
	return storeBorrowRecord(path, seatRecoveryFile{Version: 1, Sealed: sealed})
}

func (m *Manager) readRecovery(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return nil, false, errors.New("invalid seat recovery file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	var envelope seatRecoveryFile
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, false, err
	}
	if envelope.Version == 0 && envelope.Sealed == nil {
		return raw, false, nil // credentials parked by older releases
	}
	if envelope.Version != 1 || len(envelope.Sealed) == 0 {
		return nil, false, errors.New("invalid seat recovery file")
	}
	enc, err := m.recoveryCipher(false)
	if err != nil {
		return nil, false, err
	}
	aad, err := filepath.Rel(m.State, path)
	if err != nil {
		return nil, false, err
	}
	plain, err := enc.Open(nil, nil, envelope.Sealed, []byte(aad))
	return plain, true, err
}

func (m *Manager) restoreRecovery(parked, credential string) error {
	plain, sealed, err := m.readRecovery(parked)
	if err != nil {
		return err
	}
	if !sealed {
		return moveBorrowFile(parked, credential)
	}
	existing, err := readLoanCredential(credential)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := storeBorrowFile(credential, plain); err != nil {
			return err
		}
	case err != nil:
		return err
	case !bytes.Equal(existing, plain):
		return ErrConflict
	}
	// If the process stops before removal, a retry verifies the identical file.
	return os.Remove(parked)
}
