// The device key held in memory when the platform keeps it (Android Keystore): the app unwraps it and hands it to the agent, so it is never stored in the clear.
package hubstore

import (
	"errors"
	"sync"
	"time"
)

// ErrKeyPending: the app has not handed over the device key yet (it unwraps it from the
// Android Keystore when the agent starts).
var ErrKeyPending = errors.New("waiting for this phone's key store to open the credential store")

// HeldKey is a device key delivered by the app instead of read from a file.
type HeldKey struct {
	mu      sync.Mutex
	key     []byte
	fail    string
	ready   chan struct{}
	askedAt time.Time
	// Ask requests the key from the app; it is called again when a wait finds none.
	Ask func()
	// Wait is how long a read waits for the app's answer.
	Wait time.Duration
}

// NewHeldKey returns an empty held key that asks with ask.
func NewHeldKey(ask func()) *HeldKey {
	return &HeldKey{ready: make(chan struct{}), Ask: ask, Wait: 3 * time.Second}
}

// Set stores the key the app unwrapped (32 bytes).
func (h *HeldKey) Set(key []byte) error {
	if len(key) != 32 {
		return errors.New("the device key from the app is not 32 bytes")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.key, h.fail = append([]byte(nil), key...), ""
	select {
	case <-h.ready:
	default:
		close(h.ready)
	}
	return nil
}

// Fail records why the app could not unwrap the key (the Keystore key was lost, for example).
func (h *HeldKey) Fail(why string) {
	h.mu.Lock()
	h.fail = why
	h.mu.Unlock()
}

// Has reports whether the key arrived.
func (h *HeldKey) Has() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.key != nil
}

// Source is a Store.KeySource. The app always has a key to give (it makes one the first
// time), so create changes nothing.
func (h *HeldKey) Source(bool) ([]byte, error) {
	h.mu.Lock()
	key, fail, ready := h.key, h.fail, h.ready
	h.mu.Unlock()
	if key != nil {
		return append([]byte(nil), key...), nil
	}
	if fail != "" {
		return nil, ErrRecovery
	}
	h.mu.Lock()
	ask := h.Ask != nil && time.Since(h.askedAt) > 5*time.Second
	if ask {
		h.askedAt = time.Now()
	}
	h.mu.Unlock()
	if ask {
		h.Ask()
	}
	select {
	case <-ready:
		return h.Source(false)
	case <-time.After(h.Wait):
		return nil, ErrKeyPending
	}
}
