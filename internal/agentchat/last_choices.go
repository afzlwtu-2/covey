// The profile, model, effort and permission mode last picked for each sign-in (provider or provider/account), kept so a new chat starts with them already chosen instead of asking again.
package agentchat

import (
	"path/filepath"
	"strings"
)

// LastChoice is one sign-in's last model, effort and permission mode.
type LastChoice struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Mode   string `json:"mode,omitempty"`
}

// LastProfile is the sign-in, model, effort and permission mode most recently used on this device.
type LastProfile struct {
	Provider string `json:"provider"`
	Account  string `json:"account,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

func (m *Manager) lastChoicesFile() string {
	return filepath.Join(m.State, "agentchat", "last-choices.json")
}

func (m *Manager) lastProfileFile() string {
	return filepath.Join(m.State, "agentchat", "last-profile.json")
}

// LastChoices returns the remembered choices by sign-in key.
func (m *Manager) LastChoices() map[string]LastChoice {
	out := map[string]LastChoice{}
	readJSON(m.lastChoicesFile(), &out)
	return out
}

// LastProfile returns the most recently used profile and settings, if any.
func (m *Manager) LastProfile() *LastProfile {
	var p LastProfile
	readJSON(m.lastProfileFile(), &p)
	if strings.TrimSpace(p.Provider) == "" {
		return nil
	}
	return &p
}

// choiceKey names a sign-in like the app does: "claude", or "claude/ch" for an account.
func choiceKey(provider, account string) string {
	if account == "" {
		return provider
	}
	return provider + "/" + account
}

type choicePick struct{ provider, account, model, effort, mode string }

// rememberChoices stores the profile, models, efforts and permission mode a started chat was
// given (a single agent or every target of a plan).
func (m *Manager) rememberChoices(req CreateRequest) {
	var picks []choicePick
	mode := strings.TrimSpace(req.Mode)
	if req.Plan != nil {
		for _, t := range req.Plan.Targets {
			picks = append(picks, choicePick{t.Provider, t.Account, t.Model, t.Effort, mode})
		}
		if f := req.Plan.Fallback; f != nil {
			picks = append(picks, choicePick{f.Provider, f.Account, f.Model, f.Effort, mode})
		}
	} else {
		picks = append(picks, choicePick{req.Provider, req.Account, req.Model, req.Effort, mode})
	}
	m.saveRemembered(picks, true)
}

// rememberConfig updates remembered profile/model/effort/mode when the user changes them in a chat.
func (m *Manager) rememberConfig(info Info, req ConfigRequest) {
	var picks []choicePick
	updateProfile := false
	mode := strings.TrimSpace(info.Mode)
	if req.Mode != nil {
		mode = strings.TrimSpace(*req.Mode)
	}
	if req.Switch != nil && strings.TrimSpace(req.Switch.Provider) != "" {
		updateProfile = true
		picks = append(picks, choicePick{
			provider: req.Switch.Provider,
			account:  req.Switch.Account,
			model:    firstNonEmpty(req.Switch.Model, info.Model),
			effort:   firstNonEmpty(req.Switch.Effort, info.Effort),
			mode:     mode,
		})
	} else if req.Model != nil || req.Effort != nil || req.Mode != nil {
		updateProfile = true
		picks = append(picks, choicePick{
			provider: info.Provider,
			account:  info.Account,
			model:    info.Model,
			effort:   info.Effort,
			mode:     mode,
		})
	}
	if req.Plan != nil {
		for _, t := range req.Plan.Targets {
			picks = append(picks, choicePick{t.Provider, t.Account, t.Model, t.Effort, mode})
		}
		if f := req.Plan.Fallback; f != nil {
			picks = append(picks, choicePick{f.Provider, f.Account, f.Model, f.Effort, mode})
		}
	}
	if len(picks) > 0 {
		m.saveRemembered(picks, updateProfile)
	}
}

func (m *Manager) saveRemembered(picks []choicePick, updateLastProfile bool) {
	m.setMu.Lock()
	defer m.setMu.Unlock()
	all := map[string]LastChoice{}
	readJSON(m.lastChoicesFile(), &all)
	changed := false
	var first *LastProfile
	for _, p := range picks {
		prov := strings.TrimSpace(p.provider)
		acct := strings.TrimSpace(p.account)
		model := strings.TrimSpace(p.model)
		effort := strings.TrimSpace(p.effort)
		mode := strings.TrimSpace(p.mode)
		if prov == "" {
			continue
		}
		if first == nil && updateLastProfile {
			first = &LastProfile{
				Provider: prov,
				Account:  acct,
				Model:    model,
				Effort:   effort,
				Mode:     mode,
			}
		}
		if model == "" && mode == "" {
			continue
		}
		k := choiceKey(prov, acct)
		cur := all[k]
		if model != "" {
			cur.Model = model
			cur.Effort = effort
		}
		if mode != "" {
			cur.Mode = mode
		}
		if all[k] != cur {
			all[k], changed = cur, true
		}
	}
	if changed {
		_ = storeBorrowRecord(m.lastChoicesFile(), all)
	}
	if first != nil {
		var prev LastProfile
		readJSON(m.lastProfileFile(), &prev)
		if first.Model == "" && prev.Provider == first.Provider && prev.Account == first.Account {
			first.Model = prev.Model
			first.Effort = prev.Effort
		}
		if first.Mode == "" && prev.Provider == first.Provider {
			first.Mode = prev.Mode
		}
		if prev != *first {
			_ = storeBorrowRecord(m.lastProfileFile(), first)
		}
	}
}
