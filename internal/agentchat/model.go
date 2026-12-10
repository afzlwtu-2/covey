// Package agentchat runs coding-agent chats (Claude Code, Codex, Antigravity, Qwen Code and any ACP agent) inside the Covey agent, in each CLI's own structured protocol, so the apps can show and steer them without a terminal.
package agentchat

// Item kinds in a chat timeline.
const (
	KindUser    = "user"
	KindText    = "text"
	KindThought = "thought"
	KindTool    = "tool"
	KindPlan    = "plan"
	KindRequest = "request"
	KindNotice  = "notice"
	KindError   = "error"
)

// Request kinds.
const (
	RequestPermission = "permission"
	RequestQuestion   = "question"
)

// Session states.
const (
	StatusStarting = "starting"
	StatusIdle     = "idle"
	StatusWorking  = "working"
	StatusWaiting  = "waiting"  // a permission or a question is open
	StatusSleeping = "sleeping" // no agent process; the next prompt resumes it
	StatusError    = "error"
)

// Item is one entry of a chat: a message, a thought, a tool call, a plan or a request.
type Item struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	Time    int64      `json:"time"` // unix milliseconds
	Text    string     `json:"text,omitempty"`
	Tool    *Tool      `json:"tool,omitempty"`
	Plan    []PlanStep `json:"plan,omitempty"`
	Request *Request   `json:"request,omitempty"`
	// Streaming is true while the agent is still writing this text or thought.
	Streaming bool `json:"streaming,omitempty"`
}

// Tool is a tool call the agent made.
type Tool struct {
	Name   string `json:"name"`
	Title  string `json:"title,omitempty"`
	Kind   string `json:"kind,omitempty"`   // exec, edit, read, search, fetch, agent, other
	Status string `json:"status,omitempty"` // running, done, failed, declined
	Input  string `json:"input,omitempty"`  // command, path or query, shortened
	Output string `json:"output,omitempty"` // shortened
	Diffs  []Diff `json:"diffs,omitempty"`
}

// Diff is one file's change in unified diff form.
type Diff struct {
	Path  string `json:"path"`
	Patch string `json:"patch,omitempty"`
	Added int    `json:"added,omitempty"`
	Gone  int    `json:"removed,omitempty"`
}

// PlanStep is one entry of the agent's to-do list.
type PlanStep struct {
	Text   string `json:"text"`
	Status string `json:"status,omitempty"` // pending, in_progress, completed
}

// Request is something the agent waits for: a permission or questions.
type Request struct {
	Kind      string     `json:"kind"` // permission, question
	Title     string     `json:"title"`
	Detail    string     `json:"detail,omitempty"`
	Choices   []Choice   `json:"choices,omitempty"`
	Questions []Question `json:"questions,omitempty"`
	State     string     `json:"state"` // open, answered, cancelled
	Answer    string     `json:"answer,omitempty"`
	Diffs     []Diff     `json:"diffs,omitempty"`
}

// Choice is one permission button.
type Choice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // allow, allow_always, deny
}

// Question is one multiple-choice question; Other allows a typed answer.
type Question struct {
	ID       string    `json:"id"`
	Header   string    `json:"header,omitempty"`
	Question string    `json:"question"`
	Options  []QOption `json:"options,omitempty"`
	Multi    bool      `json:"multi,omitempty"`
	Other    bool      `json:"other,omitempty"`
}

// QOption is one answer to a Question.
type QOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Answer replies to a Request: a permission choice, answers to questions, or text.
type Answer struct {
	Request string              `json:"request"`
	Choice  string              `json:"choice,omitempty"`
	Answers map[string][]string `json:"answers,omitempty"` // question ID → labels or typed text
	Text    string              `json:"text,omitempty"`
}

// Option is a model, mode or effort the agent offers.
type Option struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Efforts     []string `json:"efforts,omitempty"` // models only
}

// Limit is one usage window (for example 5 hours or a week).
type Limit struct {
	Window      string  `json:"window"` // 5h, day, week, month or the agent's own name
	UsedPercent float64 `json:"used_percent"`
	ResetsAt    int64   `json:"resets_at,omitempty"` // unix seconds
}

// Usage is what a session has used so far.
type Usage struct {
	InputTokens  int64   `json:"input_tokens,omitempty"`
	OutputTokens int64   `json:"output_tokens,omitempty"`
	ContextUsed  int64   `json:"context_used,omitempty"`
	ContextSize  int64   `json:"context_size,omitempty"`
	CostUSD      float64 `json:"cost_usd,omitempty"`
}

// Info describes a chat without its items.
type Info struct {
	ID           string   `json:"id"`
	Provider     string   `json:"provider"`
	ProviderName string   `json:"provider_name"`
	Title        string   `json:"title"`
	Cwd          string   `json:"cwd"`
	Model        string   `json:"model,omitempty"`
	Mode         string   `json:"mode,omitempty"`
	Effort       string   `json:"effort,omitempty"`
	Models       []Option `json:"models,omitempty"`
	Modes        []Option `json:"modes,omitempty"`
	NativeID     string   `json:"native_id,omitempty"`
	Status       string   `json:"status"`
	Live         bool     `json:"live"`
	Activity     string   `json:"activity,omitempty"`
	Error        string   `json:"error,omitempty"`
	Created      int64    `json:"created"`
	Updated      int64    `json:"updated"`
	Seq          int64    `json:"seq"`
	Usage        *Usage   `json:"usage,omitempty"`
	Limits       []Limit  `json:"limits,omitempty"`
	Terminal     []string `json:"terminal,omitempty"` // command that continues this chat in a terminal
	Unread       bool     `json:"unread,omitempty"`
	TurnStarted  int64    `json:"turn_started,omitempty"` // unix ms of the running turn
}

// Events is what changed in a chat after a sequence number.
type Events struct {
	Seq    int64   `json:"seq"`
	Reset  bool    `json:"reset,omitempty"` // Items replace everything the client had
	More   bool    `json:"more,omitempty"`  // older items exist before the first one (reset only)
	Info   *Info   `json:"info,omitempty"`
	Items  []Item  `json:"items,omitempty"`
	Deltas []Delta `json:"deltas,omitempty"`
}

// Delta appends text to an item the client already has.
type Delta struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// CreateRequest starts a chat or resumes an agent's saved session.
type CreateRequest struct {
	Provider string `json:"provider"`
	Cwd      string `json:"cwd"`
	Model    string `json:"model,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Resume   string `json:"resume,omitempty"` // the agent's own session ID
	Title    string `json:"title,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

// ConfigRequest changes a chat's model, mode or effort.
type ConfigRequest struct {
	Model  *string `json:"model,omitempty"`
	Mode   *string `json:"mode,omitempty"`
	Effort *string `json:"effort,omitempty"`
}

// HistoryEntry is a session saved by an agent itself (started in a terminal or in Covey).
type HistoryEntry struct {
	Provider string `json:"provider"`
	NativeID string `json:"native_id"`
	Title    string `json:"title"`
	Cwd      string `json:"cwd,omitempty"`
	Updated  int64  `json:"updated"`        // unix ms
	Chat     string `json:"chat,omitempty"` // the Covey chat that has it open
}

// Quota is an agent account's usage limits.
type Quota struct {
	Provider string  `json:"provider"`
	Name     string  `json:"name"`
	Plan     string  `json:"plan,omitempty"`
	Limits   []Limit `json:"limits,omitempty"`
	Text     string  `json:"text,omitempty"` // the agent's own readout when it has no structured form
	Error    string  `json:"error,omitempty"`
	Updated  int64   `json:"updated"` // unix seconds
}
