package agents

import (
	"encoding/json"
	"time"
)

// Item is one entry of a session's conversation (API covey-agents/1).
type Item struct {
	ID        string       `json:"id"`
	Kind      string       `json:"kind"` // user, assistant, reasoning, tool, permission, plan, notice
	At        string       `json:"at"`
	Text      string       `json:"text,omitempty"`
	Markdown  string       `json:"markdown,omitempty"`
	Streaming bool         `json:"streaming,omitempty"`
	ToolKind  string       `json:"toolKind,omitempty"`
	Title     string       `json:"title,omitempty"`
	Status    string       `json:"status,omitempty"`
	Input     string       `json:"input,omitempty"`
	Output    string       `json:"output,omitempty"`
	Diff      string       `json:"diff,omitempty"`
	RequestID string       `json:"requestId,omitempty"`
	Summary   string       `json:"summary,omitempty"`
	Detail    string       `json:"detail,omitempty"`
	Options   []PermOption `json:"options,omitempty"`
	Resolved  string       `json:"resolved,omitempty"`
	Steps     []PlanStep   `json:"steps,omitempty"`
	Error     bool         `json:"error,omitempty"`
}

type PermOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Allow bool   `json:"allow"`
}

type PlanStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// storedItem is the journal form (every field, compact).
type storedItem Item

// MarshalJSON writes the per-kind wire shape of the spec.
func (it Item) MarshalJSON() ([]byte, error) {
	m := map[string]any{"id": it.ID, "kind": it.Kind, "at": it.At}
	opt := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	switch it.Kind {
	case "user":
		m["text"] = it.Text
	case "assistant":
		m["markdown"], m["streaming"] = it.Markdown, it.Streaming
	case "reasoning":
		m["text"], m["streaming"] = it.Text, it.Streaming
	case "tool":
		m["toolKind"], m["title"], m["status"] = it.ToolKind, it.Title, it.Status
		opt("input", it.Input)
		opt("output", it.Output)
		opt("diff", it.Diff)
	case "permission":
		opts := it.Options
		if opts == nil {
			opts = []PermOption{}
		}
		m["requestId"], m["summary"], m["options"] = it.RequestID, it.Summary, opts
		opt("detail", it.Detail)
		opt("resolved", it.Resolved)
	case "plan":
		steps := it.Steps
		if steps == nil {
			steps = []PlanStep{}
		}
		m["steps"] = steps
	case "notice":
		m["text"], m["error"] = it.Text, it.Error
	}
	return json.Marshal(m)
}

// Summary describes a session in lists and event streams.
type Summary struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerId"`
	Title      string `json:"title"`
	Cwd        string `json:"cwd"`
	Status     string `json:"status"` // running, waiting, idle, error, ended
	Model      string `json:"model"`
	Mode       string `json:"mode"`
	UpdatedAt  string `json:"updatedAt"`
	Preview    string `json:"preview"`
	Muted      bool   `json:"muted,omitempty"`
}

func nowStamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

const (
	maxToolOutput = 256 << 10
	maxToolInput  = 16 << 10
	maxDiff       = 512 << 10
)

func toolKindFor(acpKind, name string) string {
	if len(name) > 5 && name[:5] == "mcp__" {
		return "mcp"
	}
	switch acpKind {
	case "execute":
		return "shell"
	case "edit", "delete", "move":
		return "edit"
	case "read":
		return "read"
	case "search":
		return "search"
	case "fetch":
		return "web"
	}
	return "other"
}

func toolStatusFor(acp string) string {
	switch acp {
	case "completed":
		return "done"
	case "failed":
		return "failed"
	}
	return "running"
}

// toolInputText renders an agent's raw tool input: the command for shell tools, else compact JSON.
func toolInputText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		for _, k := range []string{"command", "cmd"} {
			switch v := obj[k].(type) {
			case string:
				return clipText(v, maxToolInput)
			case []any:
				out := ""
				for i, p := range v {
					if s, ok := p.(string); ok {
						if i > 0 {
							out += " "
						}
						out += s
					}
				}
				if out != "" {
					return clipText(out, maxToolInput)
				}
			}
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return clipText(s, maxToolInput)
	}
	return clipText(string(raw), maxToolInput)
}

func rawOutputText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		for _, k := range []string{"output", "stdout", "content", "result"} {
			if v, ok := obj[k].(string); ok && v != "" {
				return v
			}
		}
	}
	return string(raw)
}

// applyToolCall merges an ACP tool_call / tool_call_update into a tool item.
func applyToolCall(it *Item, tc acpToolCall) {
	if tc.Title != nil && *tc.Title != "" {
		it.Title = clipText(*tc.Title, 512)
	}
	name := ""
	if tc.Name != nil {
		name = *tc.Name
	}
	if tc.Kind != nil || it.ToolKind == "" {
		k := ""
		if tc.Kind != nil {
			k = *tc.Kind
		}
		it.ToolKind = toolKindFor(k, name)
	}
	if tc.Status != nil {
		it.Status = toolStatusFor(*tc.Status)
	} else if it.Status == "" {
		it.Status = "running"
	}
	if in := toolInputText(tc.RawInput); in != "" {
		it.Input = in
	} else if it.Input == "" && len(tc.Locations) > 0 {
		it.Input = tc.Locations[0].Path
	}
	if tc.HasContent {
		out, diff := "", ""
		for _, c := range tc.Content {
			switch c.Type {
			case "content":
				if c.Content != nil {
					if t := c.Content.plain(); t != "" {
						if out != "" {
							out += "\n"
						}
						out += t
					}
				}
			case "diff":
				diff += unifiedDiff(c.Path, c.OldText, c.NewText)
			case "terminal":
				// No terminal capability is advertised; nothing to embed.
			}
		}
		if out != "" {
			it.Output = clipText(out, maxToolOutput)
		}
		if diff != "" {
			it.Diff = clipText(diff, maxDiff)
		}
	}
	if it.Output == "" {
		if o := rawOutputText(tc.RawOutput); o != "" {
			it.Output = clipText(o, maxToolOutput)
		}
	}
	if it.Title == "" {
		it.Title = "Tool call"
	}
}
