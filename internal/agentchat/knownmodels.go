// Remembers each sign-in's models and efforts as its agent last reported them (STATE/agentchat/models.json), so New chat can offer a model and an effort before the agent starts.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
)

// KnownModels are one sign-in's models from its last chat.
type KnownModels struct {
	Models []Option `json:"models"`
	// Model and Effort are what that chat used last (the agent's default when not chosen).
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	At     int64  `json:"at"`
}

var knownMu sync.Mutex

func (m *Manager) knownPath() string { return filepath.Join(m.State, "agentchat", "models.json") }

// knownKey is "provider" for the default sign-in, else "provider/account".
func knownKey(provider, account string) string {
	if account == "" {
		return provider
	}
	return provider + "/" + account
}

// Known returns every sign-in's remembered models, keyed by knownKey.
func (m *Manager) Known() map[string]KnownModels {
	knownMu.Lock()
	defer knownMu.Unlock()
	return m.readKnown()
}

func (m *Manager) readKnown() map[string]KnownModels {
	out := map[string]KnownModels{}
	if b, err := os.ReadFile(m.knownPath()); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// rememberModels keeps a chat's model list once its agent reported one; the file changes only
// when the list or the choice does.
func (m *Manager) rememberModels(info Info) {
	if len(info.Models) == 0 || info.Provider == "" {
		return
	}
	knownMu.Lock()
	defer knownMu.Unlock()
	all := m.readKnown()
	key := knownKey(info.Provider, info.Account)
	old := all[key]
	// Agents that report efforts for the current model only (ACP) keep the others' from
	// earlier chats.
	before := map[string][]string{}
	for _, o := range old.Models {
		before[o.ID] = o.Efforts
	}
	models := make([]Option, len(info.Models))
	copy(models, info.Models)
	for k := range models {
		if len(models[k].Efforts) == 0 && models[k].ID != info.Model {
			models[k].Efforts = before[models[k].ID]
		}
	}
	info.Models = models
	if reflect.DeepEqual(old.Models, info.Models) && old.Model == info.Model && old.Effort == info.Effort {
		return
	}
	all[key] = KnownModels{Models: info.Models, Model: info.Model, Effort: info.Effort, At: nowMS()}
	b, err := json.MarshalIndent(all, "", " ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.knownPath()), 0o700)
	_ = writeAtomic(m.knownPath(), b)
}
