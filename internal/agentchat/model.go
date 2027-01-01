// Package agentchat runs coding-agent chats (Claude Code, Codex, Antigravity, Qwen Code and any ACP agent) inside the Covey agent, in each CLI's own structured protocol, so the apps can show and steer them without a terminal.
package agentchat

import "encoding/json"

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
	// KindOpen is a page the agent opened on the device operating the chat (operator.go).
	KindOpen = "open"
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
	NoticeKind string     `json:"notice_kind,omitempty"` // CLI notice, warning, alert, tip or offer
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Time       int64      `json:"time"` // unix milliseconds
	Text       string     `json:"text,omitempty"`
	Tool       *Tool      `json:"tool,omitempty"`
	Plan       []PlanStep `json:"plan,omitempty"`
	Request    *Request   `json:"request,omitempty"`
	// Streaming is true while the agent is still writing this text or thought.
	Streaming bool `json:"streaming,omitempty"`
	// Parent is the item ID of the subagent (agent tool call) this item belongs to.
	Parent string `json:"parent,omitempty"`
	// Agent describes a subagent the agent started (on agent tool items).
	Agent *SubAgent `json:"agent,omitempty"`
	// Files are the files the owner attached to this message.
	Files []Attachment `json:"files,omitempty"`
	// Queued marks a message sent while the agent worked that it has not read yet. It moves to
	// where the agent read it, as in the agents' CLIs.
	Queued bool `json:"queued,omitempty"`
	// Target is the device an open item is for: a paired device's ID, or empty for the
	// device the chat runs on.
	Target string `json:"target,omitempty"`
	// Opened says what became of an open item on its device's desktop: OpenDone, OpenFailed,
	// or "" when the chat screen there opens it.
	Opened string `json:"opened,omitempty"`
}

// What the desktop did with an open item.
const (
	OpenDone   = "done"
	OpenFailed = "failed"
)

// SubAgent is a helper agent a chat's agent started (Claude's Task, Codex's spawnAgent).
type SubAgent struct {
	Type       string `json:"type,omitempty"`   // subagent type or model
	Status     string `json:"status,omitempty"` // running, done, failed
	Background bool   `json:"background,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Task       string `json:"task,omitempty"` // its background task, which stops on its own (StopTask)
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
	State     string     `json:"state"` // open, answered, dismissed (closed without an answer), cancelled
	Answer    string     `json:"answer,omitempty"`
	Diffs     []Diff     `json:"diffs,omitempty"`
	// AnswerAt is when Covey answers an attended question for the owner (Unix ms). It goes to 0
	// and AnswerHeld is set once they type or pick something: the question then waits for them.
	AnswerAt   int64 `json:"answer_at,omitempty"`
	AnswerHeld bool  `json:"answer_held,omitempty"`

	tool         string          // the tool a permission is for (Bash, exec, …), for automatic answers
	input        json.RawMessage // its input
	requireOwner bool            // an MCP server requested a user confirmation
	tracked      trackedQuestion // the Requests panel entry linked to this Covey question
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

	automatic bool // Covey, rather than the owner, chose an answer
}

// Option is a model, mode or effort the agent offers.
type Option struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Efforts     []string `json:"efforts,omitempty"` // models only
	// NoImages marks a model that does not see images (attached images go as their paths).
	NoImages bool `json:"no_images,omitempty"`
}

// Limit is one usage window (for example 5 hours or a week).
type Limit struct {
	Window      string  `json:"window"` // 5h, day, week, month or the agent's own name
	UsedPercent float64 `json:"used_percent"`
	ResetsAt    int64   `json:"resets_at,omitempty"` // unix seconds
}

// Usage is what a session has used so far.
type Usage struct {
	// InputTokens counts every input token the agent sent, cached or not.
	InputTokens  int64 `json:"input_tokens,omitempty"`
	OutputTokens int64 `json:"output_tokens,omitempty"`
	// Of InputTokens, those read from the prompt cache and those written to it.
	CacheReadTokens  int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
	// Of OutputTokens, the model's reasoning (Codex's reasoningOutputTokens, Claude's
	// thinking tokens), which the CLIs report apart.
	ReasoningTokens int64 `json:"reasoning_tokens,omitempty"`
	ContextUsed     int64 `json:"context_used,omitempty"`
	ContextSize     int64 `json:"context_size,omitempty"`
	// ContextCompactAt is where the agent compacts by itself (Claude Code compacts
	// 1M-token models at 400k), or 0 when it does not say.
	ContextCompactAt int64   `json:"context_compact_at,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
}

// Info describes a chat without its items.
type Info struct {
	ID              string   `json:"id"`
	Provider        string   `json:"provider"`
	ProviderName    string   `json:"provider_name"`
	Title           string   `json:"title"`
	Cwd             string   `json:"cwd"`
	Quick           bool     `json:"quick,omitempty"` // isolated temporary Quick Chat (/tmp/chat-id-xxxxxxx)
	Model           string   `json:"model,omitempty"`
	Mode            string   `json:"mode,omitempty"`
	ActiveMode      string   `json:"active_mode,omitempty"` // Codex permission mode captured at turn start
	Effort          string   `json:"effort,omitempty"`
	Models          []Option `json:"models,omitempty"`
	Modes           []Option `json:"modes,omitempty"`
	NativeID        string   `json:"native_id,omitempty"`
	Status          string   `json:"status"`
	Live            bool     `json:"live"`
	Activity        string   `json:"activity,omitempty"`
	Error           string   `json:"error,omitempty"`
	Created         int64    `json:"created"`
	Updated         int64    `json:"updated"`
	Seq             int64    `json:"seq"`
	Usage           *Usage   `json:"usage,omitempty"`
	Limits          []Limit  `json:"limits,omitempty"`
	ProjectSettings bool     `json:"project_settings,omitempty"` // alerts and modes are shared by folder

	// NeedsAttention is set in list replies while an owner answer is outstanding.
	NeedsAttention bool `json:"needs_attention,omitempty"`

	// AccountLimits are the sign-in's windows from its last readout (the chat's own Limits come
	// from the agent as it works and may name fewer windows).
	AccountLimits []Limit  `json:"account_limits,omitempty"`
	Terminal      []string `json:"terminal,omitempty"` // command that continues this chat in a terminal
	Unread        bool     `json:"unread,omitempty"`
	TurnStarted   int64    `json:"turn_started,omitempty"` // unix ms of the running turn
	TurnTokens    int64    `json:"turn_tokens,omitempty"`  // output tokens of the running turn so far
	// WorkedMS is how long the agent has worked in this chat over its ended turns (add the
	// running turn's time since TurnStarted for the total).
	WorkedMS int64 `json:"worked_ms,omitempty"`
	// LastTurnMS is how long the most recent completed turn ran (ms).
	LastTurnMS int64 `json:"last_turn_ms,omitempty"`
	// LastWorked is when the agent last worked on a turn in this chat (unix ms).
	LastWorked int64 `json:"last_worked,omitempty"`
	// ResolvedModel is the exact model reported by the agent, even for an alias like default.
	ResolvedModel string `json:"resolved_model,omitempty"`
	// ModelSwitch is set while the agent answers with a model it picked itself (model_switch.go).
	ModelSwitch *ModelSwitch `json:"model_switch,omitempty"`
	// Images is true when the agent takes images in a message (see Option.NoImages per model).
	Images   bool  `json:"images,omitempty"`
	turnBase int64 // Usage.OutputTokens when the turn started
	// Account is the agent sign-in the chat runs with (a Covey sign-in, login or borrowed one); empty is the default.
	Account string `json:"account,omitempty"`
	// AccountLabel names the sign-in for the app (set per reply, never saved): Account, or for
	// the default one the held sign-in it is the same account as, else "default".
	AccountLabel string `json:"account_label,omitempty"`
	// InTerminal is the running CLI session that has this chat open in a terminal (set per
	// reply, never saved).
	InTerminal string `json:"in_terminal,omitempty"`
	// Group ties chats started together (parallel agents).
	Group string `json:"group,omitempty"`
	// Workspace organizes chats into owner-defined workspaces (Personal and the names they add).
	Workspace string `json:"workspace,omitempty"`
	// Worktree is the git worktree Covey made for this chat, if any.
	Worktree string `json:"worktree,omitempty"`
	// Loop sends "continue" whenever a turn ends and no background work is left.
	Loop bool `json:"loop,omitempty"`
	// LoopNote says why the loop paused, when it did.
	LoopNote string `json:"loop_note,omitempty"`
	// QuotaWait is when a chat (looping, switching or WaitQuota) whose agents are all at their usage limits checks them
	// again (Unix ms; 0: not waiting), and QuotaWhy what the last check found.
	QuotaWait int64  `json:"quota_wait,omitempty"`
	QuotaWhy  string `json:"quota_why,omitempty"`
	// LoopPrompt is the message loop mode sends after each turn (empty: "continue").
	LoopPrompt string `json:"loop_prompt,omitempty"`
	// LoopAlert is how the owner hears that the loop stopped by itself (the agent has nothing
	// left, or errors outlasted the retries): "ring" repeats the alert tone until the
	// notification is seen, "notify" alerts once (empty: ring).
	LoopAlert string `json:"loop_alert,omitempty"`
	// RetryLimit caps the automatic retries after a temporary service error (nil: the default,
	// 0: none).
	RetryLimit *int `json:"retry_limit,omitempty"`
	// RetryAlert is how the owner hears that errors outlasted the retries (ring or notify;
	// empty: ring while the loop is on, notify otherwise).
	RetryAlert string `json:"retry_alert,omitempty"`
	// Retrying is the retry waiting to be sent (1-based; 0: none), sent at RetryAt (Unix ms).
	Retrying int   `json:"retrying,omitempty"`
	RetryAt  int64 `json:"retry_at,omitempty"`
	// AgentRetry is the agent's own retry of a failed API request within the running turn
	// (Claude's api_retry: attempt of AgentRetryMax, the next at AgentRetryAt, Unix ms), and
	// AgentRetryWhy what failed. Cleared when the agent's reply streams again.
	AgentRetry    int    `json:"agent_retry,omitempty"`
	AgentRetryMax int    `json:"agent_retry_max,omitempty"`
	AgentRetryAt  int64  `json:"agent_retry_at,omitempty"`
	AgentRetryWhy string `json:"agent_retry_why,omitempty"`
	// Interaction is attended, unattended or empty (follow the device's mode).
	Interaction string `json:"interaction,omitempty"`
	// CPU is default (scheduled like everything else) or least (only the CPU nothing else
	// needs, cpu.go). Empty only where the device cannot do it, or from an older Covey.
	CPU string `json:"cpu,omitempty"`
	// Failover moves the work to the next account or agent when a usage limit is hit.
	Failover bool `json:"failover,omitempty"`
	// WaitQuota keeps the chat on its own sign-in at a usage limit: it waits and continues once
	// the limit refreshes, also when Loop and Failover are off (quotawait.go).
	WaitQuota bool `json:"wait_quota,omitempty"`
	// Plan is the chat's own rotation: metered agents in order and an unmetered fallback.
	Plan *Plan `json:"plan,omitempty"`
	// Background counts the agent's background tasks (shells, subagents) still running, and
	// BackgroundTasks names them with when each started (Claude Code).
	Background      int              `json:"background,omitempty"`
	BackgroundTasks []BackgroundTask `json:"background_tasks,omitempty"`
	// Processes counts what the chat started that still runs or waits to be collected: shells,
	// browsers, servers and zombies, not the agent or its MCP servers (processes.go).
	Processes int `json:"processes"`
	// LostWork: the agent's previous process ended while background tasks still ran, so they
	// stopped. The next message tells the agent, which resumes them (lost_work.go).
	LostWork *LostWork `json:"lost_work,omitempty"`
	// Moved: the chat changed its folder and the agent has not heard of it yet (chat_move.go).
	Moved *MovedChat `json:"moved,omitempty"`
	// TurnRetries counts the agent's own API retries in the last turn and RetryNote says why
	// (kept after the turn so session_status can report them; reset when a turn starts).
	TurnRetries int    `json:"turn_retries,omitempty"`
	RetryNote   string `json:"retry_note,omitempty"`
	// Commands are the agent's slash commands (typed as "/name args").
	Commands []Command `json:"commands,omitempty"`
	// Queued counts messages waiting for the running turn to end.
	Queued int `json:"queued,omitempty"`
	// CompactAt compacts the context when a turn ends with this percentage of it used (97 is
	// the CLI's "3% left"; 0: the agent's own rule). CompactNext compacts once, before the
	// owner's next message (compact.go).
	CompactAt   int  `json:"compact_at,omitempty"`
	CompactNext bool `json:"compact_next,omitempty"`
	// CompactTokens is the chat's own auto-compact size (0: its profile's, -1: the agent's
	// own), and CompactLimit the one that applies (0: the agent's own); see compactlimit.go.
	CompactTokens int64 `json:"compact_tokens,omitempty"`
	CompactLimit  int64 `json:"compact_limit,omitempty"`
	// Requests counts the owner's tracked requests in this chat's list (requests.go), and
	// RequestScope names the list when it is not the project folder's (a Quick chat moved on).
	Requests     *RequestCounts `json:"requests,omitempty"`
	RequestScope string         `json:"request_scope,omitempty"`
	// From and Next link chats a failover moved work between.
	From string `json:"from,omitempty"`
	Next string `json:"next,omitempty"`
	// Parent is the chat whose agent started this one in the background: it is not in the chat
	// list, and Children counts such chats on the parent (background_chats.go).
	Parent   string       `json:"parent,omitempty"`
	Children *ChildCounts `json:"children,omitempty"`
	// Origin is the paired device that started the chat (empty: this device), which gets its
	// alerts even without subscribing here.
	Origin string `json:"origin,omitempty"`
	// AlertsTo are the devices subscribed to the chat's alerts (SelfDevice: this one) once
	// AlertsSet; before that only the device that started it (chat_alerts.go).
	AlertsTo  []string `json:"alerts_to,omitempty"`
	AlertsSet bool     `json:"alerts_set,omitempty"`
	// Operator is the device that last sent the chat a message (a paired device's ID, empty for
	// this device) and OperatorAt when; OperatorTold is the operator the agent was last told
	// about ("self" for this device). See operator.go.
	Operator     string `json:"operator,omitempty"`
	OperatorAt   int64  `json:"operator_at,omitempty"`
	OperatorTold string `json:"operator_told,omitempty"`
	// Mine tells the device asking that it started the chat (set per reply, never saved).
	Mine bool `json:"mine,omitempty"`
	// SecretWait is an agent waiting for the owner's PIN to read a credential (secrets.go);
	// HubUnlocked says the owner unlocked credentials for this chat. Neither survives a restart.
	SecretWait  *SecretWait `json:"secret_wait,omitempty"`
	HubUnlocked bool        `json:"hub_unlocked,omitempty"`
	// Stuck is the failure the agent keeps repeating (the same tool and error Settings.StuckAfter
	// times or more), cleared when that tool succeeds, the model or effort changes or the owner
	// writes; StuckTimes counts how often the chat got stuck (stuck.go).
	Stuck      *Stuck `json:"stuck,omitempty"`
	StuckTimes int    `json:"stuck_times,omitempty"`
}

// Command is a slash command an agent offers.
type Command struct {
	Name        string `json:"name"` // without the slash
	Description string `json:"description,omitempty"`
	Hint        string `json:"hint,omitempty"` // argument hint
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
	Provider  string `json:"provider"`
	Cwd       string `json:"cwd"`
	Quick     bool   `json:"quick,omitempty"` // create an isolated /tmp/chat-id-xxxxxxx folder
	Model     string `json:"model,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Resume    string `json:"resume,omitempty"` // the agent's own session ID
	Title     string `json:"title,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Account   string `json:"account,omitempty"`
	Group     string `json:"group,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	// Worktree runs the chat in a new git worktree of Cwd on its own branch.
	Worktree bool `json:"worktree,omitempty"`
	// HubTicket is an unlock the owner gave at New chat (POST /hub/store/unlock with ticket);
	// the chat may read credentials without asking.
	HubTicket   string `json:"hub_ticket,omitempty"`
	Loop        bool   `json:"loop,omitempty"`
	Interaction string `json:"interaction,omitempty"`
	Failover    bool   `json:"failover,omitempty"`
	WaitQuota   bool   `json:"wait_quota,omitempty"`
	Plan        *Plan  `json:"plan,omitempty"`
	// Loop settings; empty ones come from the device's defaults (Settings.Loop).
	LoopPrompt string   `json:"loop_prompt,omitempty"`
	LoopAlert  string   `json:"loop_alert,omitempty"`
	RetryLimit *int     `json:"retry_limit,omitempty"`
	RetryAlert string   `json:"retry_alert,omitempty"`
	cpu        string   // Info.CPU of the chat this one comes from
	parent     string   // the chat whose agent starts this one in the background
	files      []string // copied into its private folder first
	from       string
	origin     string // the paired device asking (PeerHeader)
	alertsTo   []string
	alertsSet  bool // a failover keeps the old chat's alert subscriptions
	quiet      bool // Covey's own check: not listed, saved or alerted
}

// ConfigRequest changes a chat's model, mode or effort.
type ConfigRequest struct {
	Model       *string `json:"model,omitempty"`
	Mode        *string `json:"mode,omitempty"`
	Effort      *string `json:"effort,omitempty"`
	Loop        *bool   `json:"loop,omitempty"`
	Interaction *string `json:"interaction,omitempty"`
	CPU         *string `json:"cpu,omitempty"` // default or least
	Failover    *bool   `json:"failover,omitempty"`
	WaitQuota   *bool   `json:"wait_quota,omitempty"`
	Title       *string `json:"title,omitempty"`
	LoopPrompt  *string `json:"loop_prompt,omitempty"`
	LoopAlert   *string `json:"loop_alert,omitempty"`
	RetryLimit  *int    `json:"retry_limit,omitempty"`
	RetryAlert  *string `json:"retry_alert,omitempty"`
	CompactAt   *int    `json:"compact_at,omitempty"`
	CompactNext *bool   `json:"compact_next,omitempty"`
	// CompactTokens is the chat's auto-compact size (0: its profile's, -1: the agent's own).
	CompactTokens *int64  `json:"compact_tokens,omitempty"`
	Workspace     *string `json:"workspace,omitempty"`
	// Remember makes the loop or retry settings in this request the device's defaults for new
	// chats.
	Remember bool `json:"remember,omitempty"`
	// Plan replaces the chat's work plan (sign-ins in order and a fallback; empty clears it),
	// so loop mode continues on the next one when this one stops at its limit (switch.go).
	Plan *Plan `json:"plan,omitempty"`
	// Switch moves the chat to another sign-in or agent now: in place for another sign-in of
	// the same agent, else in a new chat of the same group. The reply is the chat that holds
	// the work.
	Switch *Target `json:"switch,omitempty"`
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
	Account  string  `json:"account,omitempty"` // the sign-in; empty is the default one
	Name     string  `json:"name"`
	Plan     string  `json:"plan,omitempty"`
	Limits   []Limit `json:"limits,omitempty"`
	Text     string  `json:"text,omitempty"` // the agent's own readout when it has no structured form
	Error    string  `json:"error,omitempty"`
	Updated  int64   `json:"updated"` // unix seconds
	// Warmed is when Covey last started this account's 5-hour window (unix seconds).
	Warmed int64 `json:"warmed,omitempty"`
	// Active marks the sign-in new terminals use (AccountQuotas only).
	Active bool `json:"active,omitempty"`
	// SignIn: the read failed because the sign-in expired or was revoked, and Covey can sign
	// it in again (POST /accounts/agy-login with again).
	SignIn bool `json:"signin,omitempty"`
	// Group is the profile workspace this sign-in belongs to (Paid Profiles, Free Profiles,
	// Borrowed Profiles, or a custom name).
	Group        string `json:"group,omitempty"`
	BorrowedFrom string `json:"borrowed_from,omitempty"`
	LentTo       string `json:"lent_to,omitempty"`
	HoldState    string `json:"hold_state,omitempty"`
	// SeatAccount and Seat: the account this sign-in is a seat of and its number, so a limits
	// list can show one row per account (AccountQuotas only).
	SeatAccount string `json:"seat_account,omitempty"`
	Seat        int    `json:"seat,omitempty"`
	// Stale, ReportedBy and ReportedByName describe a reading a Server Agent (the Seat Hub)
	// serves without reading anything itself (hub_custody.go): a device that borrowed the seat
	// read it and reported it. Updated is when that device read it (0: no reading yet), Stale
	// that it is older than hubQuotaFresh or missing, ReportedBy the reading device's ID.
	Stale          bool   `json:"stale,omitempty"`
	ReportedBy     string `json:"reported_by,omitempty"`
	ReportedByName string `json:"reported_by_name,omitempty"`
}

// MCPServer is one MCP server an agent has configured.
type MCPServer struct {
	Name      string   `json:"name"`
	Status    string   `json:"status"` // connected, pending, failed, disabled, needs-auth, unknown
	Enabled   bool     `json:"enabled"`
	Transport string   `json:"transport,omitempty"`
	Scope     string   `json:"scope,omitempty"`
	Tools     []string `json:"tools,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// MCPList is an agent's MCP servers and what Covey can change.
type MCPList struct {
	Servers   []MCPServer `json:"servers"`
	CanToggle bool        `json:"can_toggle"`
	Note      string      `json:"note,omitempty"`
}

// Plan is a work plan: up to a few metered agents (5-hour or weekly limits) that take turns as
// each one's limit runs out, and an unmetered fallback used only while all of them are out.
// Work moves back from the fallback as soon as one of them has quota again.
type Plan struct {
	Targets  []Target `json:"targets"`
	Fallback *Target  `json:"fallback,omitempty"`
}
