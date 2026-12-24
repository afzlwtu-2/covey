// Agents that change a chat's model by themselves (a safety check, an overloaded or retired model, a reroute): what was chosen, what answers now and why, so the model chip and picker agree and the owner can switch back.
package agentchat

import (
	"regexp"
	"strings"
)

// ModelSwitch is a model the agent picked itself, in place of the chosen Info.Model.
type ModelSwitch struct {
	From string `json:"from,omitempty"` // the exact model it left, when known
	To   string `json:"to"`             // the exact model that answers now
	Why  string `json:"why,omitempty"`  // one plain sentence
	// Turn is true when the chosen model is tried again with the next message. Otherwise the
	// chat stays on To, also after its agent restarts, until a model is picked.
	Turn bool  `json:"turn,omitempty"`
	At   int64 `json:"at"`
}

// switchModel records that the agent answers with another model than the chosen one.
func (i *Info) switchModel(from, to, why string, turn bool) {
	if to == "" {
		return
	}
	i.ResolvedModel = to
	i.ModelSwitch = &ModelSwitch{From: from, To: to, Why: why, Turn: turn, At: nowMS()}
}

// chosenModel ends a switch: the chosen model answers (again).
func (i *Info) chosenModel() {
	if sw := i.ModelSwitch; sw != nil {
		i.ResolvedModel, i.ModelSwitch = sw.From, nil
		if sw.To == i.Model { // an ACP agent's change is the chat's model already
			i.ResolvedModel = ""
		}
	}
}

// acpModel notes a model change an ACP agent reports, which is the chat's model from then on.
// asked is what Covey last asked for: that one is no switch. It returns the notice to show.
func (i *Info) acpModel(before, asked string) string {
	if i.Model == before || before == "" {
		return ""
	}
	i.ResolvedModel, i.ModelSwitch = "", nil
	if i.Model == asked {
		return ""
	}
	i.ModelSwitch = &ModelSwitch{From: before, To: i.Model, At: nowMS(),
		Why: "The agent changed it. The chat stays on this model until you pick another."}
	name := func(id string) string {
		for _, o := range i.Models {
			if o.ID == id && o.Name != "" {
				return o.Name
			}
		}
		return id
	}
	return "The agent changed the model from " + name(before) + " to " + name(i.Model)
}

// startModel is the model to start the chat's agent with: the one a lasting switch left it on,
// as the agent's own resume does, else the chosen one.
func (i Info) startModel() string {
	if sw := i.ModelSwitch; sw != nil && !sw.Turn {
		return sw.To
	}
	return i.Model
}

// claudeAnswered notes the model of a Claude reply. A reply from another model than the chosen
// one counts as a switch even when Claude Code said nothing about it.
func (i *Info) claudeAnswered(model string) {
	if sw := i.ModelSwitch; sw != nil && sw.To == model {
		i.ResolvedModel = model
		return
	}
	same, known := claudeModelIs(i.Models, i.Model, model)
	switch {
	case known && !same:
		from := i.ResolvedModel
		if ok, _ := claudeModelIs(i.Models, i.Model, from); !ok {
			from = ""
		}
		i.switchModel(from, model, "", true)
	default:
		i.ModelSwitch, i.ResolvedModel = nil, model
	}
}

var claudeVersion = regexp.MustCompile(`(?i)\b(opus|sonnet|haiku|fable)[ -](\d+(?:[.-]\d{1,2})?)\b`)

// claudeModelIs reports whether an exact model is the chosen option, by the family and version
// its name, ID or description gives ("Opus 5.6"). known is false when they do not say.
func claudeModelIs(models []Option, chosen, exact string) (same, known bool) {
	texts := []string{chosen}
	for _, o := range models {
		if o.ID == chosen {
			texts = append(texts, o.Name, o.Description)
			break
		}
	}
	got := claudeVersion.FindStringSubmatch(exact)
	if got == nil {
		return false, false
	}
	for _, t := range texts {
		if want := claudeVersion.FindStringSubmatch(t); want != nil {
			return strings.EqualFold(want[1], got[1]) &&
				strings.ReplaceAll(want[2], ".", "-") == strings.ReplaceAll(got[2], ".", "-"), true
		}
	}
	return false, false
}

// claudeSwitch reads Claude Code's own word that it changed the model; ok is false for other
// lines and for a side question's fallback, which leaves the chat's model alone.
func claudeSwitch(l claudeLine) (why string, turn, ok bool) {
	if l.FallbackModel == "" || l.Scope == "local" {
		return "", false, false
	}
	switch l.Subtype {
	case "model_refusal_fallback":
		return "A safety check flagged a message. The chat stays on this model until you pick another.", false, true
	case "model_consent_fallback":
		return "The chosen model needs usage credits. The chat stays on this model until you pick another.", false, true
	case "model_fallback":
		cause := map[string]string{
			"model_not_found":   "The chosen model is not available.",
			"permission_denied": "This sign-in has no access to the chosen model.",
			"overloaded":        "The chosen model is overloaded.",
			"server_error":      "The chosen model had a service error.",
			"model_blocked":     "The chosen model is turned off for now.",
		}[l.Trigger]
		return firstNonEmpty(cause, "The chosen model failed.") + " It is tried again with your next message.", true, true
	}
	return "", false, false
}
