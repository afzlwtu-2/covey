package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Registry lists the agents outside Covey's own sessions (a T3 Code thread, for example) that
// have been started or opened in the Agents tab, and which of them are muted. Only these may
// raise alerts: an agent the Agents tab has never shown never alerts. Covey's own sessions
// keep their mute flag in their metadata.
type Registry struct {
	mu      sync.Mutex
	path    string
	entries map[string]TrackedEntry
}

// TrackedEntry is one tracked agent.
type TrackedEntry struct {
	Muted bool   `json:"muted,omitempty"`
	Since string `json:"since"`
}

const maxTracked = 2000

// ValidTrackedKey accepts "t3:<thread id>"-style keys: a short scheme and an identifier.
func ValidTrackedKey(key string) bool {
	scheme, id, ok := strings.Cut(key, ":")
	if !ok || len(key) > 200 || id == "" || scheme == "" || len(scheme) > 12 {
		return false
	}
	for _, r := range key {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

// OpenRegistry loads the list saved under stateDir (empty when there is none).
func OpenRegistry(stateDir string) *Registry {
	r := &Registry{path: filepath.Join(stateDir, "agents", "tracked.json"), entries: map[string]TrackedEntry{}}
	if raw, err := os.ReadFile(r.path); err == nil {
		_ = json.Unmarshal(raw, &r.entries)
	}
	if r.entries == nil {
		r.entries = map[string]TrackedEntry{}
	}
	return r
}

func (r *Registry) saveLocked() {
	_ = os.MkdirAll(filepath.Dir(r.path), 0o700)
	_ = writeJSONAtomic(r.path, r.entries)
}

// Track records that the agent was started or opened in the Agents tab.
func (r *Registry) Track(key string) bool {
	if r == nil || !ValidTrackedKey(key) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.entries[key]; ok {
		return true
	}
	if len(r.entries) >= maxTracked {
		return false
	}
	r.entries[key] = TrackedEntry{Since: time.Now().UTC().Format(time.RFC3339)}
	r.saveLocked()
	return true
}

// SetMuted tracks the agent and sets whether its alerts are silenced.
func (r *Registry) SetMuted(key string, muted bool) bool {
	if !r.Track(key) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[key]
	if e.Muted != muted {
		e.Muted = muted
		r.entries[key] = e
		r.saveLocked()
	}
	return true
}

// Allows reports whether the agent is tracked and not muted.
func (r *Registry) Allows(key string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[key]
	return ok && !e.Muted
}

// Snapshot copies the tracked agents.
func (r *Registry) Snapshot() map[string]TrackedEntry {
	out := map[string]TrackedEntry{}
	if r == nil {
		return out
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.entries {
		out[k] = v
	}
	return out
}
