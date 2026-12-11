// Reads the prompt from a Claude Code UserPromptSubmit hook event, which names the tmux tab.
package alerts

import "encoding/json"

// ClaudePrompt returns the text of a Claude Code UserPromptSubmit event, and whether raw is one.
func ClaudePrompt(raw []byte) (string, bool) {
	var ev struct {
		Event  string `json:"hook_event_name"`
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Event != "UserPromptSubmit" {
		return "", false
	}
	return ev.Prompt, true
}
