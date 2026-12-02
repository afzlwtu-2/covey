package agents

import "strings"

// The four permission modes the Agents tab offers, least to most permissive.
var UIModes = []string{"approval-required", "auto-accept-edits", "auto", "full-access"}

var uiModeLabels = map[string]string{
	"approval-required": "Approval required",
	"auto-accept-edits": "Auto-accept edits",
	"auto":              "Auto",
	"full-access":       "Full access",
}

func validUIMode(m string) bool { _, ok := uiModeLabels[m]; return ok }

// Matching is on normalized (lowercase, alphanumeric) ids first, then names. Exact tokens
// avoid accidents such as Claude's "dontAsk" matching "ask".
var modePatterns = map[string]struct{ exact, contains []string }{
	"approval-required": {
		exact:    []string{"default", "ask", "alwaysask", "manual", "normal", "readonly", "suggest", "approvalrequired"},
		contains: []string{"alwaysask", "requireapproval", "approvalrequired"},
	},
	"auto-accept-edits": {
		exact:    []string{"acceptedits", "autoedit", "autoedits", "autoaccept", "autoacceptedits"},
		contains: []string{"acceptedit", "autoedit"},
	},
	"auto": {
		exact: []string{"auto", "autonomous", "automatic"},
	},
	"full-access": {
		exact:    []string{"bypasspermissions", "yolo", "fullaccess", "full", "dangerfullaccess", "bypass"},
		contains: []string{"bypass", "yolo", "fullaccess"},
	},
}

func normMode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// exactModeFor returns the advertised mode that matches a UI mode, or "".
func exactModeFor(ui string, modes []acpMode) string {
	p, ok := modePatterns[ui]
	if !ok {
		return ""
	}
	pass := func(field func(acpMode) string, list []string, contains bool) string {
		for _, m := range modes {
			v := normMode(field(m))
			if v == "" {
				continue
			}
			for _, t := range list {
				if (!contains && v == t) || (contains && strings.Contains(v, t)) {
					return m.ID
				}
			}
		}
		return ""
	}
	id := func(m acpMode) string { return m.ID }
	name := func(m acpMode) string { return m.Name }
	for _, try := range []func() string{
		func() string { return pass(id, p.exact, false) },
		func() string { return pass(id, p.contains, true) },
		func() string { return pass(name, p.exact, false) },
		func() string { return pass(name, p.contains, true) },
	} {
		if v := try(); v != "" {
			return v
		}
	}
	return ""
}

// mapMode picks the advertised mode for a UI mode. Without an exact match it falls back to a
// less permissive UI mode, never a more permissive one; "" means nothing safe matched.
func mapMode(ui string, modes []acpMode) (agentMode, effectiveUI string) {
	idx := -1
	for i, m := range UIModes {
		if m == ui {
			idx = i
		}
	}
	for i := idx; i >= 0; i-- {
		if v := exactModeFor(UIModes[i], modes); v != "" {
			return v, UIModes[i]
		}
	}
	return "", ""
}

// uiModeFor maps an agent's current mode back to the UI mode that selects it exactly ("" when
// it is something else, such as a plan mode).
func uiModeFor(agentMode string, modes []acpMode) string {
	for _, ui := range UIModes {
		if exactModeFor(ui, modes) == agentMode && agentMode != "" {
			return ui
		}
	}
	return ""
}

func modeName(id string, modes []acpMode) string {
	for _, m := range modes {
		if m.ID == id && m.Name != "" {
			return m.Name
		}
	}
	return id
}
