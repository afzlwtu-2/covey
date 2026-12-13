package storage

import (
	"errors"
	"strings"
)

// SSH names let `ssh NAME` reach a paired device through Covey without DNS or Tailscale.
// A device chooses its own name (advertised to paired devices), and the owner of this
// device can override it locally for any paired device.
const (
	selfSSHNameKey     = "ssh.self-name"
	peerSSHNamePrefix  = "peer-ssh-name."  // advertised by the device itself
	peerSSHAliasPrefix = "peer-ssh-alias." // set on this device
)

// ErrInvalidSSHName explains the accepted SSH name form.
var ErrInvalidSSHName = errors.New("SSH name must be 1–63 lowercase letters, digits or hyphens, starting with a letter or digit")

// NormalizeSSHName lowercases and trims a name; it returns "" for an invalid name.
func NormalizeSSHName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || len(name) > 63 || name[0] == '-' || strings.HasSuffix(name, "-") {
		return ""
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return ""
		}
	}
	return name
}

func (s *Store) setOptionalSSHName(key, name string) error {
	if strings.TrimSpace(name) == "" {
		_, err := s.DB.Exec("DELETE FROM preferences WHERE key=?", key)
		return err
	}
	clean := NormalizeSSHName(name)
	if clean == "" {
		return ErrInvalidSSHName
	}
	return s.SetPreference(key, clean)
}

// SelfSSHName is the name this device advertises to paired devices, or "".
func (s *Store) SelfSSHName() string {
	v, _, _ := s.Preference(selfSSHNameKey)
	return NormalizeSSHName(v)
}

// SetSelfSSHName stores (or with "" clears) this device's advertised SSH name.
func (s *Store) SetSelfSSHName(name string) error { return s.setOptionalSSHName(selfSSHNameKey, name) }

// PeerSSHNames returns the name a paired device advertises and the local override.
func (s *Store) PeerSSHNames(id string) (advertised, local string) {
	a, _, _ := s.Preference(peerSSHNamePrefix + id)
	l, _, _ := s.Preference(peerSSHAliasPrefix + id)
	return NormalizeSSHName(a), NormalizeSSHName(l)
}

// RecordPeerSSHName keeps the name a paired device advertised ("" clears it).
func (s *Store) RecordPeerSSHName(id, name string) error {
	if NormalizeSSHName(name) == "" {
		name = ""
	}
	if a, _ := s.PeerSSHNames(id); a == NormalizeSSHName(name) {
		return nil
	}
	return s.setOptionalSSHName(peerSSHNamePrefix+id, name)
}

// SetPeerSSHAlias sets (or with "" clears) this device's own SSH name for a paired device.
func (s *Store) SetPeerSSHAlias(id, name string) error {
	p, err := s.Peer(id)
	if err != nil || p.Status != "paired" {
		return ErrDenied
	}
	return s.setOptionalSSHName(peerSSHAliasPrefix+id, name)
}

const peerSSHHostKeyPrefix = "peer-ssh-host-key."

// PeerSSHHostKey is the SSH host key a paired device reported over its pinned mTLS identity
// (authorized_keys form), or "".
func (s *Store) PeerSSHHostKey(id string) string {
	v, _, _ := s.Preference(peerSSHHostKeyPrefix + id)
	return v
}

// RecordPeerSSHHostKey saves the device's reported SSH host key; it reports whether it changed.
func (s *Store) RecordPeerSSHHostKey(id, key string) (bool, error) {
	if key == "" || s.PeerSSHHostKey(id) == key {
		return false, nil
	}
	return true, s.SetPreference(peerSSHHostKeyPrefix+id, key)
}
