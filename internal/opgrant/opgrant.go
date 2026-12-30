// Package opgrant keeps operator grants: short-lived tokens a device that operates a chat on another device hands to that device, so the chat's agent may use this device's browser, localhost ports or Developer Mode (scopes) while the owner works with it.
package opgrant

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Header carries a grant's token on requests between devices.
const Header = "X-Covey-Operator-Grant"

// Scopes an operator grant can carry.
const (
	ScopeBrowser = "browser" // the built-in browser (Android) or a Covey-started browser (Linux) over CDP
	ScopePorts   = "ports"   // this device's localhost services, and the chat device's ports exposed here
	ScopeDev     = "dev"     // Developer Mode on this device
	// ScopeAccounts lets the browser start from a copy of the owner's signed-in profile
	// (with ScopeBrowser); off unless the owner turns it on.
	ScopeAccounts = "accounts"
)

// AllScopes lists every scope, in the order settings show them.
var AllScopes = []string{ScopeBrowser, ScopeAccounts, ScopePorts, ScopeDev}

// DefaultScopes are on until the owner changes them.
var DefaultScopes = []string{ScopeBrowser, ScopePorts}

// DefaultTTL is how long a grant lasts after the operator's last message.
const DefaultTTL = 12 * time.Hour

// Each message issues a fresh token: keepPerChat are kept per chat, keepNewChat for chats being
// started (their ID is not known yet) and keepPerPeer per device in all.
const (
	keepPerChat = 2
	keepNewChat = 8
	keepPerPeer = 32
)

// Grant is one issued token, stored by its hash only.
type Grant struct {
	Hash    string   `json:"hash"`
	Peer    string   `json:"peer"` // the device ID the grant was given to
	Chat    string   `json:"chat,omitempty"`
	Scopes  []string `json:"scopes"`
	Issued  int64    `json:"issued"`  // Unix ms
	Expires int64    `json:"expires"` // Unix ms
}

// Allows reports whether the grant carries scope.
func (g Grant) Allows(scope string) bool { return slices.Contains(g.Scopes, scope) }

var (
	ErrNoGrant = errors.New("no operator grant: the owner has not operated a chat of this device from here, or it expired")
	ErrScope   = errors.New("the operating device does not let agents use that")
)

// Store keeps grants in memory and in a 0600 file under the state folder.
type Store struct {
	path string
	mu   sync.Mutex
	list []Grant
	now  func() time.Time
	// read is the file as last read or written: the add-ons' programs share it.
	read os.FileInfo
}

// Open loads the grants under state (a missing file is an empty store).
func Open(state string) *Store {
	s := &Store{path: filepath.Join(state, "operator-grants.json"), now: time.Now}
	s.refreshLocked()
	return s
}

// refreshLocked reads grants another program of this device saved since.
func (s *Store) refreshLocked() {
	st, err := os.Stat(s.path)
	if err != nil || s.read != nil && os.SameFile(st, s.read) && st.ModTime().Equal(s.read.ModTime()) {
		return
	}
	if b, err := os.ReadFile(s.path); err == nil {
		var list []Grant
		if json.Unmarshal(b, &list) == nil {
			s.list, s.read = list, st
		}
	}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Issue makes a new token for peer with scopes, valid for ttl, and returns it. Older grants for
// the peer stay valid until they expire, apart from the oldest beyond the keep limits.
func (s *Store) Issue(peer, chat string, scopes []string, ttl time.Duration) (string, Grant, error) {
	if peer == "" || len(scopes) == 0 {
		return "", Grant{}, ErrNoGrant
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", Grant{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	now := s.now()
	g := Grant{Hash: hashToken(token), Peer: peer, Chat: chat, Scopes: slices.Clone(scopes), Issued: now.UnixMilli(), Expires: now.Add(ttl).UnixMilli()}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	// Each message to a chat brings it a fresh token, so a chat needs only its latest (and the
	// one before, should that message not have arrived); a new chat's ID is not known yet.
	perChat := keepPerChat
	if chat == "" {
		perChat = keepNewChat
	}
	s.list = trimOldest(s.list, func(x Grant) bool { return x.Peer == peer && x.Chat == chat }, perChat-1)
	s.list = trimOldest(s.list, func(x Grant) bool { return x.Peer == peer }, keepPerPeer-1)
	s.list = append(s.list, g)
	return token, g, s.saveLocked()
}

// Check finds the live grant for token given to peer and checks scope ("" checks only that
// it is live).
func (s *Store) Check(token, peer, scope string) (Grant, error) {
	if token == "" {
		return Grant{}, ErrNoGrant
	}
	h := hashToken(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	now := s.now().UnixMilli()
	for _, g := range s.list {
		if subtle.ConstantTimeCompare([]byte(g.Hash), []byte(h)) != 1 {
			continue
		}
		if g.Peer != peer || g.Expires <= now {
			return Grant{}, ErrNoGrant
		}
		if scope != "" && !g.Allows(scope) {
			return g, ErrScope
		}
		return g, nil
	}
	return Grant{}, ErrNoGrant
}

// Limit takes scopes the owner turned off out of every live grant, so a change in settings
// applies at once.
func (s *Store) Limit(allowed []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	changed := false
	for i, g := range s.list {
		var keep []string
		for _, sc := range g.Scopes {
			if slices.Contains(allowed, sc) {
				keep = append(keep, sc)
			}
		}
		if len(keep) != len(g.Scopes) {
			s.list[i].Scopes, changed = keep, true
		}
	}
	if changed {
		_ = s.saveLocked()
	}
}

// Revoke ends every grant given to peer ("" ends all).
func (s *Store) Revoke(peer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	var keep []Grant
	for _, g := range s.list {
		if peer != "" && g.Peer != peer {
			keep = append(keep, g)
		}
	}
	s.list = keep
	_ = s.saveLocked()
}

// List returns the live grants (hashes only).
func (s *Store) List() []Grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	return slices.Clone(s.list)
}

// pruneLocked starts every change and listing, on the newest saved grants.
func (s *Store) pruneLocked() {
	s.refreshLocked()
	now := s.now().UnixMilli()
	s.list = slices.DeleteFunc(s.list, func(g Grant) bool { return g.Expires <= now })
}

func (s *Store) saveLocked() error {
	b, err := json.Marshal(s.list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.read, _ = os.Stat(s.path)
	return nil
}

// trimOldest drops the oldest grants matching match until at most keep remain (the list is in
// issue order).
func trimOldest(list []Grant, match func(Grant) bool, keep int) []Grant {
	n := 0
	for _, x := range list {
		if match(x) {
			n++
		}
	}
	drop := n - keep
	if drop <= 0 {
		return list
	}
	out := list[:0:0]
	for _, x := range list {
		if drop > 0 && match(x) {
			drop--
			continue
		}
		out = append(out, x)
	}
	return out
}
