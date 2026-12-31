// Remembers each sign-in's models and efforts as its agent last reported them (STATE/agentchat/models.json), so New chat can offer a model and an effort before the agent starts.
package agentchat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// KnownModels are one sign-in's models from its last chat.
type KnownModels struct {
	Models []Option `json:"models"`
	// Model and Effort are what that chat used last (the agent's default when not chosen).
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Modes are the permission modes the agent offered, for New chat's Permissions choice.
	Modes []Option `json:"modes,omitempty"`
	At    int64    `json:"at"`
	// Read is when the sign-in's own agent last gave the list here (Unix ms; 0: handed over by
	// another device), and Stamp the CLI that gave it.
	Read  int64  `json:"read,omitempty"`
	Stamp string `json:"stamp,omitempty"`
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
	if reflect.DeepEqual(old.Models, info.Models) && old.Model == info.Model && old.Effort == info.Effort &&
		(len(info.Modes) == 0 || reflect.DeepEqual(old.Modes, info.Modes)) {
		return
	}
	modes := info.Modes
	if len(modes) == 0 {
		modes = old.Modes
	}
	next := KnownModels{Models: info.Models, Model: info.Model, Effort: info.Effort, Modes: modes, At: nowMS(), Read: old.Read, Stamp: old.Stamp}
	if p, err := m.provider(info.Provider); err == nil && !reflect.DeepEqual(old.Models, info.Models) {
		next.Read, next.Stamp = next.At, m.binaryStamp(p)
	}
	all[key] = next
	m.writeKnown(all)
}

// writeKnown stores the lists (knownMu held).
func (m *Manager) writeKnown(all map[string]KnownModels) {
	b, err := json.MarshalIndent(all, "", " ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.knownPath()), 0o700)
	_ = writeAtomic(m.knownPath(), b)
}

func cloneKnownModels(km KnownModels, clearChoice bool) *KnownModels {
	out := KnownModels{
		Models: make([]Option, len(km.Models)),
		Modes:  slices.Clone(km.Modes),
		At:     km.At,
	}
	for i, o := range km.Models {
		o.Efforts = slices.Clone(o.Efforts)
		out.Models[i] = o
	}
	if !clearChoice {
		out.Model = km.Model
		out.Effort = km.Effort
	}
	return &out
}

// knownForAccount returns remembered models for a sign-in (falling back to another sign-in of
// the same provider family so a borrower gets the full model & effort list on checkout).
func (m *Manager) knownForAccount(provider, account string) *KnownModels {
	if provider == "" {
		return nil
	}
	all := m.Known()
	if km, ok := all[knownKey(provider, account)]; ok && len(km.Models) > 0 {
		return cloneKnownModels(km, false)
	}
	fam := loginFamily(provider)
	var sameAccount, sameFamily *KnownModels
	for k, km := range all {
		if len(km.Models) == 0 {
			continue
		}
		kProv, kAcc, _ := strings.Cut(k, "/")
		if loginFamily(kProv) != fam {
			continue
		}
		if kAcc == account {
			if sameAccount == nil || km.At > sameAccount.At {
				sameAccount = cloneKnownModels(km, false)
			}
			continue
		}
		if sameFamily == nil || km.At > sameFamily.At {
			sameFamily = cloneKnownModels(km, true)
		}
	}
	if sameAccount != nil {
		return sameAccount
	}
	return sameFamily
}

// seedKnownModels stores remembered models handed over by a lender when this device has not yet
// observed any models for that local sign-in.
func (m *Manager) seedKnownModels(provider, account string, km KnownModels) {
	if len(km.Models) == 0 || provider == "" {
		return
	}
	knownMu.Lock()
	defer knownMu.Unlock()
	all := m.readKnown()
	key := knownKey(provider, account)
	if len(all[key].Models) > 0 {
		return
	}
	seeded := *cloneKnownModels(km, false)
	if seeded.At == 0 {
		seeded.At = nowMS()
	}
	all[key] = seeded
	m.writeKnown(all)
}

// providerModes are the permission modes New chat offers per agent: Claude Code's and Codex's
// are fixed, an ACP agent's are the ones it reported in its last chat here.
func (m *Manager) providerModes() map[string][]Option {
	out := map[string][]Option{}
	known := m.Known()
	for _, p := range m.Providers() {
		switch {
		case p.Protocol == ProtoClaude:
			out[p.ID] = claudeModes
		case p.Protocol == ProtoCodex:
			out[p.ID] = codexModes
		default:
			modes := known[p.ID].Modes
			if len(modes) == 0 {
				// ACP reports its native modes at session/new. Offer Ask and YOLO before
				// the first chat and select the native mode once it is known.
				modes = []Option{{Name: "Ask", Description: "Ask before edits and commands"}, coveyYOLOOption}
			} else {
				clean := make([]Option, len(modes))
				for i, opt := range modes {
					if strings.EqualFold(strings.TrimSpace(opt.Name), "default") ||
						strings.EqualFold(strings.TrimSpace(opt.Name), "default permissions") {
						opt.Name = "Ask"
					}
					clean[i] = opt
				}
				modes = clean
			}
			out[p.ID] = modes
		}
	}
	return out
}
