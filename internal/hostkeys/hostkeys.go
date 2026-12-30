// Package hostkeys keeps this device's one SSH host key, which every Covey SSH server presents and paired devices check.
package hostkeys

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/crypto/ssh"
)

// AppFilesDir returns the Android app files directory for a state/var
// root: the folder holding Termux's usr and home (com.termux layout).
func AppFilesDir(varRoot string) string {
	cleaned := filepath.Clean(varRoot)
	candidates := []string{
		filepath.Dir(filepath.Dir(filepath.Dir(cleaned))), // <files>/covey/tailnet/node -> <files>
		filepath.Dir(filepath.Dir(cleaned)),               // <files>/covey/tailnet -> <files>
		filepath.Dir(cleaned),                             // <files>/covey -> <files>
		cleaned,
	}
	for _, cand := range candidates {
		coveyShell := filepath.Join(cand, "usr", "bin", "covey-ssh-shell")
		if st, err := os.Stat(coveyShell); err == nil && !st.IsDir() {
			return cand
		}
	}
	return candidates[0]
}

// Path is the file holding the device's one SSH host key under Covey's state
// directory: Covey's mTLS SSH, its Tailscale SSH and its managed OpenSSH all present it.
func Path(stateDir string) string {
	if runtime.GOOS == "android" {
		return filepath.Join(stateDir, "ssh", "covey_host_ed25519_key")
	}
	return filepath.Join(stateDir, "ssh", "ssh_host_ed25519_key")
}

// LoadOrCreate retains the first selected key across Termux setup.
func LoadOrCreate(varRoot string) ([]ssh.Signer, error) {
	if varRoot == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		signer, err := ssh.NewSignerFromKey(priv)
		if err != nil {
			return nil, err
		}
		return []ssh.Signer{signer}, nil
	}
	keyPath := Path(varRoot)
	var previous []string
	if runtime.GOOS == "android" {
		home := AppFilesDir(varRoot)
		previous = []string{filepath.Join(home, "usr", "etc", "ssh", "ssh_host_ed25519_key"), filepath.Join(varRoot, "ssh", "ssh_host_ed25519_key")}
	}
	key, err := persistedHostKey(keyPath, previous...)
	if err != nil {
		return nil, err
	}
	return []ssh.Signer{key}, nil
}

func persistedHostKey(path string, previous ...string) (ssh.Signer, error) {
	raw, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return ssh.ParsePrivateKey(raw)
	}
	// Preserve the key presented by an existing installation.
	for _, candidate := range previous {
		raw, err = os.ReadFile(candidate)
		if err != nil {
			continue
		}
		if _, err = ssh.ParsePrivateKey(raw); err == nil {
			break
		}
	}
	if len(raw) == 0 || err != nil {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(priv, "")
		if err != nil {
			return nil, err
		}
		raw = pem.EncodeToMemory(block)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	temporary, err := os.CreateTemp(dir, ".ssh-host-key-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(temporary.Name())
	_, writeErr := temporary.Write(raw)
	if err := errors.Join(writeErr, temporary.Close()); err != nil {
		return nil, err
	}
	if err := linkFile(temporary.Name(), path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			// Some Android builds refuse hard links inside app storage. Create the key
			// exclusively instead, so a refused link no longer leaves the device without
			// an SSH host key.
			err = createExclusive(path, raw)
		}
		if err != nil {
			if !errors.Is(err, os.ErrExist) {
				return nil, fmt.Errorf("write SSH host key: %w", err)
			}
			raw, err = os.ReadFile(path)
			if err != nil {
				return nil, err
			}
		}
	}
	return ssh.ParsePrivateKey(raw)
}

// linkFile is a variable so tests can simulate a filesystem that refuses hard links.
var linkFile = os.Link

// createExclusive writes a new private file and fails with os.ErrExist when it is already there.
func createExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(path)
	}
	return err
}
