// Remembers where each agent compacts a chat by itself (STATE/agentchat/compact.json, by provider and context size), so a chat shows its context against that point before its agent has answered in this run.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

var (
	compactMu   sync.Mutex
	compactSeen = map[string]map[string]int64{} // state dir → key → point (0: no auto-compact)
)

func (m *Manager) compactPath() string { return filepath.Join(m.State, "agentchat", "compact.json") }

func compactKey(provider string, size int64) string {
	return provider + "/" + strconv.FormatInt(size, 10)
}

// compactPointsLocked loads the remembered points once per state dir.
func (m *Manager) compactPointsLocked() map[string]int64 {
	all, ok := compactSeen[m.State]
	if !ok {
		all = map[string]int64{}
		if b, err := os.ReadFile(m.compactPath()); err == nil {
			_ = json.Unmarshal(b, &all)
		}
		compactSeen[m.State] = all
	}
	return all
}

// knownCompactPoint is where provider last compacted a context of this size by itself, and
// whether it ever said.
func (m *Manager) knownCompactPoint(provider string, size int64) (int64, bool) {
	if m == nil || m.State == "" || provider == "" || size <= 0 {
		return 0, false
	}
	compactMu.Lock()
	defer compactMu.Unlock()
	at, ok := m.compactPointsLocked()[compactKey(provider, size)]
	return at, ok
}

// rememberCompactPoint keeps what the agent said (0 when its auto-compact is off).
func (m *Manager) rememberCompactPoint(provider string, size, at int64) {
	if m == nil || m.State == "" || provider == "" || size <= 0 {
		return
	}
	compactMu.Lock()
	defer compactMu.Unlock()
	all := m.compactPointsLocked()
	key := compactKey(provider, size)
	if old, ok := all[key]; ok && old == at {
		return
	}
	all[key] = at
	b, err := json.MarshalIndent(all, "", " ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.compactPath()), 0o700)
	_ = writeAtomic(m.compactPath(), b)
}

// fillCompactPoint gives a chat that knows its context size but not where its agent compacts
// the point remembered from earlier chats.
func (m *Manager) fillCompactPoint(i *Info) {
	if i.Usage == nil || i.Usage.ContextSize <= 0 || i.Usage.ContextCompactAt > 0 {
		return
	}
	at, ok := m.knownCompactPoint(i.Provider, i.Usage.ContextSize)
	if !ok {
		at = defaultCompactPoint(i.Provider, i.Usage.ContextSize)
	}
	if at > 0 && at < i.Usage.ContextSize {
		i.Usage.ContextCompactAt = at
	}
}

// defaultCompactPoint is where an agent compacts by itself before it has told Covey: Claude
// Code's model default for 1M-token models is 400k (get_context_usage, autocompactSource
// "model-default", Claude Code 2.1.345). What the agent reports replaces it.
func defaultCompactPoint(provider string, size int64) int64 {
	if provider == "claude" && size >= 1000000 {
		return 400000
	}
	return 0
}
