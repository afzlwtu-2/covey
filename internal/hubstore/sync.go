// Zero-knowledge encrypted credential store sync helpers: exports and applies store public/recovery metadata, encrypted index and blobs verified by XXH64 while keeping each device's PINWrap, IndexDev and device key strictly local.
package hubstore

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

// ErrSyncConflict reports that this device already holds a non-empty credential store with a
// different public key than the synced server store, so syncing refuses to overwrite it.
var ErrSyncConflict = errors.New("this device has a different credential store than the synced server")

// SyncMeta is the device-independent cryptographic metadata of a store: safe to replicate on
// a Covey Server Agent because PINWrap, Salt, N, IndexDev and hub-device.key are excluded.
type SyncMeta struct {
	V         int    `json:"v"`
	Pub       []byte `json:"pub"`
	RecSalt   []byte `json:"rec_salt"`
	RecWrap   []byte `json:"rec_wrap"`
	IndexSeal []byte `json:"index_seal"`
	Created   int64  `json:"created"`
}

// Valid reports whether m holds the required cryptographic fields for a v1 store.
func (m SyncMeta) Valid() bool {
	return m.V == 1 && len(m.Pub) == 32 && len(m.RecSalt) > 0 && len(m.RecWrap) > 0 && len(m.IndexSeal) > 0
}

// PubHex returns the hex-encoded X25519 public key identifying this store.
func (m SyncMeta) PubHex() string { return hex.EncodeToString(m.Pub) }

// SyncBlobMeta describes one encrypted credential blob on disk.
type SyncBlobMeta struct {
	XXH64     string `json:"xxh64"`
	Size      int64  `json:"size"`
	UpdatedMS int64  `json:"updated_ms"`
}

// SyncSnapshot summarizes a local store's encrypted files for incremental XXH64 sync.
type SyncSnapshot struct {
	Meta           SyncMeta                `json:"meta"`
	IndexXXH64     string                  `json:"index_xxh64"`
	IndexSize      int64                   `json:"index_size"`
	IndexUpdatedMS int64                   `json:"index_updated_ms"`
	Blobs          map[string]SyncBlobMeta `json:"blobs"`
}

// ValidBlobID reports whether id is a safe hex blob filename stem.
func ValidBlobID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func xxh64Hex(b []byte) string { return fmt.Sprintf("%016x", xxhash.Sum64(b)) }

// SyncSnapshot reads the store's device-independent metadata and encrypted file hashes.
// It returns (snap, false, nil) when no store has been set up yet.
func (s *Store) SyncSnapshot() (SyncSnapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMeta()
	if errors.Is(err, ErrNoStore) {
		return SyncSnapshot{}, false, nil
	}
	if err != nil {
		return SyncSnapshot{}, false, err
	}
	idxBytes, err := os.ReadFile(s.indexPath())
	if err != nil {
		return SyncSnapshot{}, false, err
	}
	idxInfo, err := os.Stat(s.indexPath())
	if err != nil {
		return SyncSnapshot{}, false, err
	}
	updatedMS := m.SyncUpdated
	if mt := idxInfo.ModTime().UnixMilli(); mt > updatedMS {
		updatedMS = mt
	}
	if updatedMS <= 0 {
		updatedMS = m.Created
	}
	blobs := map[string]SyncBlobMeta{}
	entries, err := os.ReadDir(filepath.Join(s.dir, "blobs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return SyncSnapshot{}, false, err
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".enc") {
			continue
		}
		id := strings.TrimSuffix(de.Name(), ".enc")
		if !ValidBlobID(id) {
			continue
		}
		full := s.blobPath(id)
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		st, err := de.Info()
		if err != nil {
			continue
		}
		blobs[id] = SyncBlobMeta{
			XXH64:     xxh64Hex(b),
			Size:      int64(len(b)),
			UpdatedMS: st.ModTime().UnixMilli(),
		}
	}
	return SyncSnapshot{
		Meta: SyncMeta{
			V:         m.V,
			Pub:       append([]byte(nil), m.Pub...),
			RecSalt:   append([]byte(nil), m.RecSalt...),
			RecWrap:   append([]byte(nil), m.RecWrap...),
			IndexSeal: append([]byte(nil), m.IndexSeal...),
			Created:   m.Created,
		},
		IndexXXH64:     xxh64Hex(idxBytes),
		IndexSize:      int64(len(idxBytes)),
		IndexUpdatedMS: updatedMS,
		Blobs:          blobs,
	}, true, nil
}

// ReadSyncIndex returns the raw encrypted index.enc bytes and their XXH64 hash.
func (s *Store) ReadSyncIndex() ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.indexPath())
	if err != nil {
		return nil, "", err
	}
	return b, xxh64Hex(b), nil
}

// ReadSyncBlob returns one raw encrypted blob's bytes and XXH64 hash.
func (s *Store) ReadSyncBlob(id string) ([]byte, string, error) {
	if !ValidBlobID(id) {
		return nil, "", ErrBadName
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.blobPath(id))
	if err != nil {
		return nil, "", err
	}
	return b, xxh64Hex(b), nil
}

// ApplySync installs a synced encrypted index and blobs from the Covey Server while keeping
// this device's own PINWrap, Salt, N, IndexDev and hub-device.key intact whenever the store
// public key matches. On a new device (or an empty store), it writes only shared metadata so
// Status reports NeedsRecovery until the owner unlocks once with the recovery key.
func (s *Store) ApplySync(sm SyncMeta, indexBytes []byte, indexXXH64 string, indexUpdatedMS int64, blobs map[string][]byte, keepIDs map[string]bool) error {
	if !sm.Valid() {
		return errCorrupt
	}
	if len(indexBytes) == 0 || xxh64Hex(indexBytes) != strings.ToLower(indexXXH64) {
		return errCorrupt
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var next meta
	existing, err := s.readMeta()
	switch {
	case errors.Is(err, ErrNoStore):
		next = meta{
			V:           sm.V,
			Pub:         append([]byte(nil), sm.Pub...),
			RecSalt:     append([]byte(nil), sm.RecSalt...),
			RecWrap:     append([]byte(nil), sm.RecWrap...),
			IndexSeal:   append([]byte(nil), sm.IndexSeal...),
			Created:     sm.Created,
			SyncUpdated: indexUpdatedMS,
		}
	case err != nil:
		return err
	case bytes.Equal(existing.Pub, sm.Pub):
		// Same store: keep this device's PINWrap, Salt, N, IndexDev, Failures and RetryAt.
		next = existing
		next.RecSalt = append([]byte(nil), sm.RecSalt...)
		next.RecWrap = append([]byte(nil), sm.RecWrap...)
		next.IndexSeal = append([]byte(nil), sm.IndexSeal...)
		if indexUpdatedMS > next.SyncUpdated {
			next.SyncUpdated = indexUpdatedMS
		}
	default:
		// Different store public key: only adopt if the local store has zero entries.
		list, _, _, lerr := s.readIndex()
		if lerr != nil || len(list) > 0 {
			return ErrSyncConflict
		}
		// Empty local store: adopt the synced store cleanly; owner recovers once with recovery key.
		s.priv = nil
		s.grants = map[string]time.Time{}
		next = meta{
			V:           sm.V,
			Pub:         append([]byte(nil), sm.Pub...),
			RecSalt:     append([]byte(nil), sm.RecSalt...),
			RecWrap:     append([]byte(nil), sm.RecWrap...),
			IndexSeal:   append([]byte(nil), sm.IndexSeal...),
			Created:     sm.Created,
			SyncUpdated: indexUpdatedMS,
		}
	}

	for _, d := range []string{"blobs", "inbox"} {
		if err := os.MkdirAll(filepath.Join(s.dir, d), 0o700); err != nil {
			return err
		}
	}
	_ = os.Chmod(s.dir, 0o700)

	// Write new/updated encrypted blobs first before swapping index.enc.
	for id, data := range blobs {
		if !ValidBlobID(id) {
			return ErrBadName
		}
		if err := writeAtomic(s.blobPath(id), data); err != nil {
			return err
		}
	}

	if err := writeAtomic(s.indexPath(), indexBytes); err != nil {
		return err
	}
	if err := s.writeMeta(next); err != nil {
		return err
	}

	// Prune blobs no longer referenced by the synced snapshot.
	if keepIDs != nil {
		if entries, err := os.ReadDir(filepath.Join(s.dir, "blobs")); err == nil {
			for _, de := range entries {
				if de.IsDir() || !strings.HasSuffix(de.Name(), ".enc") {
					continue
				}
				id := strings.TrimSuffix(de.Name(), ".enc")
				if ValidBlobID(id) && !keepIDs[id] {
					_ = os.Remove(s.blobPath(id))
				}
			}
		}
	}
	return nil
}
