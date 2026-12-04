package agents

import (
	"encoding/json"
	"strings"
)

// The stable ACP subset Covey speaks as a client (schema v1, agentclientprotocol.com).

const acpProtocolVersion = 1

type acpAuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type acpInitializeResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession         bool `json:"loadSession"`
		SessionCapabilities struct {
			List *struct{} `json:"list"`
		} `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	AuthMethods []acpAuthMethod `json:"authMethods"`
	AgentInfo   *struct {
		Name    string `json:"name"`
		Title   string `json:"title"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

type acpMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type acpModeState struct {
	CurrentModeID  string    `json:"currentModeId"`
	AvailableModes []acpMode `json:"availableModes"`
}

// acpModelState is the pre-configOptions model selector some agents still send (`models`).
type acpModelState struct {
	CurrentModelID  string `json:"currentModelId"`
	AvailableModels []struct {
		ModelID string `json:"modelId"`
		Name    string `json:"name"`
	} `json:"availableModels"`
}

type acpConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type,omitempty"`
	CurrentValue json.RawMessage `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

type acpSelectValue struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

// values flattens a select option list (plain or grouped).
func (o acpConfigOption) values() []acpSelectValue {
	var raw []struct {
		acpSelectValue
		Options []acpSelectValue `json:"options"`
	}
	if json.Unmarshal(o.Options, &raw) != nil {
		return nil
	}
	var out []acpSelectValue
	for _, r := range raw {
		if r.Value != "" {
			out = append(out, r.acpSelectValue)
		}
		out = append(out, r.Options...)
	}
	return out
}

func (o acpConfigOption) current() string {
	var s string
	_ = json.Unmarshal(o.CurrentValue, &s)
	return s
}

type acpSessionResult struct {
	SessionID     string            `json:"sessionId"`
	Modes         *acpModeState     `json:"modes"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
	Models        *acpModelState    `json:"models"`
}

type acpContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	URI      string `json:"uri,omitempty"`
	Name     string `json:"name,omitempty"`
	Resource *struct {
		URI  string `json:"uri"`
		Text string `json:"text"`
	} `json:"resource,omitempty"`
}

func (b acpContentBlock) plain() string {
	switch b.Type {
	case "text":
		return b.Text
	case "resource_link":
		if b.Name != "" {
			return "[" + b.Name + "](" + b.URI + ")"
		}
		return b.URI
	case "resource":
		if b.Resource != nil {
			if b.Resource.Text != "" {
				return b.Resource.Text
			}
			return b.Resource.URI
		}
	case "image":
		return "[image]"
	case "audio":
		return "[audio]"
	}
	return ""
}

type acpToolContent struct {
	Type    string           `json:"type"`
	Content *acpContentBlock `json:"content,omitempty"`
	Path    string           `json:"path,omitempty"`
	OldText *string          `json:"oldText,omitempty"`
	NewText string           `json:"newText,omitempty"`
}

// acpToolCall carries both `tool_call` and `tool_call_update` fields; absent fields are nil.
type acpToolCall struct {
	ToolCallID string           `json:"toolCallId"`
	Title      *string          `json:"title,omitempty"`
	Name       *string          `json:"name,omitempty"`
	Kind       *string          `json:"kind,omitempty"`
	Status     *string          `json:"status,omitempty"`
	Content    []acpToolContent `json:"content,omitempty"`
	HasContent bool             `json:"-"`
	Locations  []struct {
		Path string `json:"path"`
		Line *int   `json:"line,omitempty"`
	} `json:"locations,omitempty"`
	RawInput  json.RawMessage `json:"rawInput,omitempty"`
	RawOutput json.RawMessage `json:"rawOutput,omitempty"`
}

func parseToolCall(raw json.RawMessage) (acpToolCall, error) {
	var tc acpToolCall
	if err := json.Unmarshal(raw, &tc); err != nil {
		return tc, err
	}
	var probe map[string]json.RawMessage
	_ = json.Unmarshal(raw, &probe)
	_, tc.HasContent = probe["content"]
	return tc, nil
}

type acpPlanEntry struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type acpUpdate struct {
	SessionUpdate     string            `json:"sessionUpdate"`
	RawContent        json.RawMessage   `json:"content,omitempty"` // a block for chunks, a list for tool calls
	MessageID         string            `json:"messageId,omitempty"`
	Entries           []acpPlanEntry    `json:"entries,omitempty"`
	CurrentModeID     string            `json:"currentModeId,omitempty"`
	ConfigOptions     []acpConfigOption `json:"configOptions,omitempty"`
	AvailableCommands []struct {
		Name string `json:"name"`
	} `json:"availableCommands,omitempty"`
	Title *string `json:"title,omitempty"`
}

// chunk returns the content block of a message/thought chunk.
func (u acpUpdate) chunk() *acpContentBlock {
	var b acpContentBlock
	if len(u.RawContent) == 0 || u.RawContent[0] != '{' || json.Unmarshal(u.RawContent, &b) != nil {
		return nil
	}
	return &b
}

type acpPermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type acpPermissionRequest struct {
	SessionID string                `json:"sessionId"`
	ToolCall  json.RawMessage       `json:"toolCall"`
	Options   []acpPermissionOption `json:"options"`
}

func permissionOutcome(optionID string) map[string]any {
	if optionID == "" {
		return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	}
	return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": optionID}}
}

func textPrompt(sessionID, text string) map[string]any {
	return map[string]any{"sessionId": sessionID, "prompt": []map[string]string{{"type": "text", "text": text}}}
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
