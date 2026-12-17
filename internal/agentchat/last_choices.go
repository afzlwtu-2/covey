// The model and effort last picked for each sign-in (provider or provider/account), kept so a new chat starts with them already chosen instead of asking again.
package agentchat

import (
	"path/filepath"
	"strings"
)

// LastChoice is one sign-in's last model and effort.
type LastChoice struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

func (m *Manager) lastChoicesFile() string {
	return filepath.Join(m.State, "agentchat", "last-choices.json")
}

// LastChoices returns the remembered choices by sign-in key.
func (m *Manager) LastChoices() map[string]LastChoice {
	out := map[string]LastChoice{}
	readJSON(m.lastChoicesFile(), &out)
	return out
}

// choiceKey names a sign-in like the app does: "claude", or "claude/ch" for an account.
func choiceKey(provider, account string) string {
	if account == "" {
		return provider
	}
	return provider + "/" + account
}

// rememberChoices stores the models and efforts a started chat was given (a single agent or
// every target of a plan). Nothing is stored for an entry without a model.
func (m *Manager) rememberChoices(req CreateRequest) {
	type pick struct{ provider, account, model, effort string }
	var picks []pick
	if req.Plan != nil {
		for _, t := range req.Plan.Targets {
			picks = append(picks, pick{t.Provider, t.Account, t.Model, t.Effort})
		}
		if f := req.Plan.Fallback; f != nil {
			picks = append(picks, pick{f.Provider, f.Account, f.Model, f.Effort})
		}
	} else {
		picks = append(picks, pick{req.Provider, req.Account, req.Model, req.Effort})
	}
	m.setMu.Lock()
	defer m.setMu.Unlock()
	all := map[string]LastChoice{}
	readJSON(m.lastChoicesFile(), &all)
	changed := false
	for _, p := range picks {
		if p.provider == "" || strings.TrimSpace(p.model) == "" {
			continue
		}
		c := LastChoice{Model: strings.TrimSpace(p.model), Effort: strings.TrimSpace(p.effort)}
		if k := choiceKey(p.provider, p.account); all[k] != c {
			all[k], changed = c, true
		}
	}
	if changed {
		_ = storeBorrowRecord(m.lastChoicesFile(), all)
	}
}
