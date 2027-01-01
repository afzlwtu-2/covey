// Manager owns this device's agent chats: it starts and resumes agent processes, routes prompts, answers and settings to them, stops idle ones and keeps their journals.
package agentchat

import (
	"context"
	"covey/internal/chatprocs"
	"covey/internal/hubstore"
	"covey/internal/mcpgate"
	"covey/internal/sysstats"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CoveyYOLO is the mode Covey adds for agents without their own "approve everything" mode:
// Covey answers each permission request with the agent's allow choice.
const CoveyYOLO = "covey-yolo"

// IdleStop is how long an idle chat keeps its agent process when nobody is watching it.
var IdleStop = 20 * time.Minute

// Errors the API maps to status codes.
var (
	ErrNoSession  = errors.New("no such chat")
	ErrNoProvider = errors.New("unknown agent")
	ErrBadRequest = errors.New("bad request")
	ErrBusy       = errors.New("in use")      // a lent sign-in is held elsewhere or used here
	ErrConflict   = errors.New("lease ended") // a borrower's lease is no longer valid
)

// Attention is a chat that wants the owner: it waits for an answer or finished a turn.
type Attention struct {
	Info    Info
	Title   string
	Body    string
	Waiting bool   // a permission or question is open
	Request string // its kind: permission or question
	Failed  bool   // the turn ended with an error
	// The open request, so a notification can offer its answers.
	RequestID string
	Choices   []Choice
	Questions []Question
	// Watched means a client in front is showing the chat right now, so a notification is noise.
	Watched bool
	// Here means the owner is using Covey on this device (its window in front): the alert is
	// shown here only, and the owner's other devices stay quiet.
	Here bool
}

// OperatorTarget is the device that most recently operated a chat waiting on the owner.
func (a Attention) OperatorTarget() string {
	if !a.Waiting {
		return ""
	}
	if a.Info.OperatorAt != 0 {
		return a.Info.Operator
	}
	return a.Info.Origin
}

// Manager runs chats on this device.
type Manager struct {
	readers sync.WaitGroup // background readers of limits, which tests wait for
	// ProviderEnabled is supplied by the host and is checked again before launch.
	ProviderEnabled func(string) bool
	State           string
	files           fileIndex  // the @ file search's recent folder lists
	folders         folderWalk // the new-chat folder search's walk of the home folder
	sysOnce         sync.Once
	sys             *sysstats.Sampler // `GET /v1/chat/system`: this device's CPU, RAM and GPU use
	Launcher        *Launcher
	// procSampler turns process scans into CPU use for `GET …/processes`.
	procSampler chatprocs.Sampler
	// OnAttention is called when a chat starts waiting for the owner or finishes a turn.
	OnAttention func(Attention)
	// OnNotice is called for refilled limits, paused loops, failovers and warm-ups.
	OnNotice func(Notice)
	// OnResolved is called when a chat whose alert went to the owner's other devices is
	// answered or moves on, so those devices can take the alert down.
	OnResolved func(Info)
	// OnLocalResolved is called when a chat is answered, continued, cancelled or deleted
	// so this device clears any local notification or Linux tray "needs you" badge even
	// when no alert went to other devices (and across agent restarts).
	OnLocalResolved func(Info)
	// OnActivity is called when active local work (working/waiting chats or interactive
	// sign-ins) starts or ends, so Android updates BackgroundService without waiting for a poll.
	OnActivity func()
	// NoKeeper turns the limit keeper off (tests).
	NoKeeper bool
	// loopQuietDelay overrides the idle handoff delay for this manager in tests.
	loopQuietDelay time.Duration
	// loopResumeDelay overrides how long a starting manager waits to resume loops (tests).
	loopResumeDelay time.Duration
	// stopping is set when Run's context ends: Covey's own agent is stopping or restarting,
	// so loops send nothing more and turns it cuts off are not the agent's failure.
	stopping atomic.Bool
	// DeviceKey, on Android, is the credential store's device key the app unwraps from the
	// Keystore and hands over on stdin (nil: the key file in State).
	DeviceKey *hubstore.HeldKey
	// PeerJSON makes a request to a paired device's chat API (borrowing sign-ins).
	PeerJSON func(ctx context.Context, peer, method, path string, in, out any) error
	// ProjectRequest opens a project transfer using the paired LAN transport.
	ProjectRequest func(context.Context, string, string, string, io.Reader) (*http.Response, error)
	// PeerName names a paired device.
	PeerName func(peer string) string
	// DeviceName names this device.
	DeviceName func() string
	// PeerOS is a paired device's operating system (android, linux), when known.
	PeerOS func(peer string) string
	// LocalOpen shows a web page in this device's desktop browser (nil where the chat screen
	// does that: Android's browser pane).
	LocalOpen func(ctx context.Context, url string) error
	// LocalRing rings, notifies or buzzes this device (a chat operated from here asked).
	LocalRing func(ctx context.Context, mode, message string) error
	// OperatorNotes says whether agents are told which device operates their chat; nil: once
	// the Agent Hub is active (migrated) on this device.
	OperatorNotes func() bool
	// DeviceID is this device's ID and PeerIDs its paired devices' IDs; together they order
	// the owner's devices so only one warms up an account they share.
	DeviceID func() string
	PeerIDs  func() []string
	// PeerKind is a paired device's kind as it last reported it ("server" for a Server Agent).
	PeerKind func(peer string) string
	seatHub  seatHubRuntime
	// PeerKnownOS is a paired device's operating system as last seen (stored, never dialed,
	// so asking never wakes a phone); "" when unknown. Laptops warm up before phones.
	PeerKnownOS func(peer string) string
	// OnFreeWiFiSync applies an unmetered Wi-Fi list received from the Hub onto this device.
	OnFreeWiFiSync func(list []string, updated int64)
	// GetFreeWiFi reads this device's current unmetered Wi-Fi list and timestamp for Hub sync.
	GetFreeWiFi func() (list []string, updated int64)
	// selfOS overrides runtime.GOOS in tests.
	selfOS string

	mu          sync.Mutex
	sessions    map[string]*Session
	seenNotices map[string]bool
	saveMu      sync.Mutex
	pending     map[*Session]bool
	saveWake    chan struct{}

	quotaMu      sync.Mutex
	quotas       map[string]Quota
	quotaChecked map[string]time.Time     // key → when the CLI was last asked (errors included)
	quotaFlight  map[string]chan struct{} // key → a read in progress, which other askers wait for
	agyFullReads atomic.Bool              // `agy usage` only works in the owner's home here (agyQuota)
	quotaWanted  time.Time                // the last time any device asked for limits
	quotaSeq     int64                    // counts readouts, so a device can wait for a newer one
	quotaNews    chan struct{}            // closed (and replaced) at each new readout

	histMu sync.Mutex
	hist   map[string]histCache

	setMu           sync.Mutex // settings.json
	projectChat     projectChatPolicies
	lendMu          sync.Mutex // leases.json, legacy borrows and sign-in processes
	borrowActionMu  sync.Mutex // local durable take and return
	seatMu          sync.Mutex // seats.json
	signinRuns      map[string]int
	borrows         map[string]*borrowRun
	projectBorrowMu sync.Mutex
	projectLendMu   sync.Mutex
	limitHits       map[string]int64 // provider/account → when it last stopped at a usage limit (quotaMu)
	unknownMu       sync.Mutex
	unknown         map[string]map[string]int // provider → unhandled message type → count
	smokeMu         sync.Mutex
	smokeRunning    map[string]bool
	keyringMu       sync.Mutex
	keyrings        map[string]*agyKeyring // Antigravity account → its private keyring
	agyLoginMu      sync.Mutex
	agyLogins       map[string]*agyLoginRun // Antigravity sign-ins waiting for their code
	keepMu          sync.Mutex
	keep            map[string]*keepState
	keepWake        chan struct{}
	modeMu          sync.Mutex
	modeAt          time.Time
	modeVal         string
	modeSrc         string
	hereMu          sync.Mutex
	hereAt          time.Time // the last request from a Covey window in front on this device
	stuckMu         sync.Mutex
	stuck           *stuckStore  // repeated failures by agent and model (stuck.go)
	stuckClock      func() int64 // tests: when a failure came in (nil: now)
	cliFails        cliTracks    // agent CLIs' failures in terminals (stuck_cli.go)

	childStart sync.Mutex // starting background chats, so the limit holds (background_chats.go)
	childCount sync.Mutex // their counts on the parent chat

	hub hubState // the encrypted credential store (secrets.go)

	reqMu    sync.Mutex // the owner's tracked requests by scope (requests.go)
	reqLists map[string]*RequestList

	// ModelLists says whether to ask profiles for their models in the background (nil: no).
	ModelLists  func() bool
	modelMu     sync.Mutex
	modelFlight map[string]chan struct{} // the sign-ins being asked for their models
	modelLooked time.Time

	cli cliRegistry // agent CLIs running in terminals (cli_sessions.go)
}

// NewManager loads saved chats; Run must be started for saving and idle stops.
func NewManager(state string, l *Launcher) *Manager {
	if l == nil {
		l = &Launcher{}
	}
	m := &Manager{State: state, Launcher: l, sessions: map[string]*Session{}, pending: map[*Session]bool{},
		saveWake: make(chan struct{}, 1), quotas: map[string]Quota{}, quotaChecked: map[string]time.Time{}, quotaFlight: map[string]chan struct{}{}, quotaNews: make(chan struct{}), hist: map[string]histCache{},
		keepWake: make(chan struct{}, 1)}
	if l.Deny == nil {
		l.Deny = m.denyProviderRun // a Server Agent runs no agent program (hub_custody.go)
	}
	m.loadProjectChatPolicies()
	env := m.Launcher.environ()
	entries, _ := os.ReadDir(m.sessionsDir())
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(m.sessionsDir(), e.Name())
		if s, err := loadSession(m, dir); err == nil {
			// Never keep chats rooted directly in $HOME or Termux's home directory; delete legacy
			// ones automatically on startup so the home folder never appears in Agents lists.
			if !s.info.Quick && isHomeDir(s.info.Cwd, env) {
				_ = os.RemoveAll(dir)
				continue
			}
			m.registerChat(s)
		}
	}
	m.keepUsedWorkspaces()
	m.settleChildren()
	return m
}

func (m *Manager) sessionsDir() string { return filepath.Join(m.State, "agentchat", "sessions") }

// Run saves journals and stops idle agents until ctx ends, then stops every agent.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	if !m.NoKeeper {
		go m.importAiswOnce()
	}
	m.importModeFile()
	go m.runBorrows(ctx)
	go m.runHub(ctx)
	go m.runKeeper(ctx)
	m.readers.Go(func() { m.runQuotas(ctx) })
	m.readers.Go(func() { m.runQuotaWatch(ctx) })
	go m.runSecrets(ctx)
	m.endLeftAgents()
	go m.runProcessCounts(ctx)
	m.alertLostAll()
	// Only the chats that were looping when the previous agent stopped: a loop turned on
	// after this start has its own continue (and a chat moving to another sign-in none).
	var looping, retrying []string
	m.mu.Lock()
	for id, s := range m.sessions {
		if i := s.Info(); i.Loop && i.Retrying == 0 {
			looping = append(looping, id)
		} else if i.Retrying > 0 {
			retrying = append(retrying, id) // its "continue" also goes on with a loop
		}
	}
	m.mu.Unlock()
	go m.resumeLoops(ctx, looping)
	go m.resumeRetries(ctx, retrying)
	for {
		select {
		case <-ctx.Done():
			m.stopping.Store(true)
			m.flush()
			m.mu.Lock()
			list := make([]*Session, 0, len(m.sessions))
			for _, s := range m.sessions {
				list = append(list, s)
			}
			m.mu.Unlock()
			// In parallel: each agent gets its grace to exit and let its MCP servers clean up.
			var wg sync.WaitGroup
			for _, s := range list {
				wg.Add(1)
				go func() {
					defer wg.Done()
					// Alerted after the next start (alertLostAll): this process is ending.
					if s.driver() != nil {
						s.noteLostWork("Covey's agent stopped or restarted")
						// The turn sleeps (stopDriver); resumeLoops goes on after the next start.
						if info := s.Info(); info.Loop && (info.busy() || info.Status == StatusStarting) {
							s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "The turn stopped at " +
								time.Now().UTC().Format("15:04Z") + ": Covey's agent stopped or restarted. The loop goes on when it starts again."})
						}
					}
					s.stopDriver()
				}()
			}
			wg.Wait()
			m.flushOwnedSeats()
			m.stopKeyrings()
			m.flush()
			return
		case <-m.saveWake:
			time.Sleep(400 * time.Millisecond)
			m.flush()
		case <-tick.C:
			m.stopIdle()
			m.dropOldChildren(time.Now())
		}
	}
}

func (m *Manager) saveSoon(s *Session) {
	m.saveMu.Lock()
	m.pending[s] = true
	m.saveMu.Unlock()
	select {
	case m.saveWake <- struct{}{}:
	default:
	}
}

func (m *Manager) flush() {
	m.saveStuck()
	m.saveMu.Lock()
	list := m.pending
	m.pending = map[*Session]bool{}
	m.saveMu.Unlock()
	for s := range list {
		m.mu.Lock()
		_, alive := m.sessions[s.info.ID]
		m.mu.Unlock()
		if alive {
			_ = s.save()
		}
	}
}

func (m *Manager) stopIdle() {
	m.mu.Lock()
	var idle []*Session
	for _, s := range m.sessions {
		s.mu.Lock()
		// Background shells and subagents keep the agent: stopping it would end them.
		if s.drv != nil && s.info.Status == StatusIdle && s.info.Background == 0 && s.waiters == 0 && time.Since(s.lastUse) > IdleStop {
			idle = append(idle, s)
		}
		s.mu.Unlock()
	}
	m.mu.Unlock()
	for _, s := range idle {
		s.stopDriverWhy("stopped after 20 minutes idle", true)
	}
}

func (m *Manager) permitsProvider(id string) bool {
	// A Server Agent runs none of them; it keeps the sign-ins of whichever the owner's devices use.
	if m.ProviderEnabled == nil || m.custodyOnly() {
		return true
	}
	switch id {
	case "claude-acp":
		id = "claude"
	case "codex", "claude", "agy", "qwen", "gemini", "opencode":
	default:
		id = "acp"
	}
	return m.ProviderEnabled(id)
}

// Providers lists the agents and whether each is installed here.
func (m *Manager) Providers() []ProviderStatus {
	list, custom := loadProviders(m.State)
	out := make([]ProviderStatus, 0, len(list))
	for _, p := range list {
		if !m.permitsProvider(p.ID) {
			continue
		}
		path := ""
		if len(p.Command) > 0 {
			path = m.Launcher.lookPath(p.Command[0])
		}
		out = append(out, ProviderStatus{Provider: p, Available: path != "", Path: path, Custom: custom[p.ID]})
	}
	return out
}

func (m *Manager) provider(id string) (Provider, error) {
	if !m.permitsProvider(id) {
		return Provider{}, ErrNoProvider
	}
	list, _ := loadProviders(m.State)
	for _, p := range list {
		if p.ID == id {
			return p, nil
		}
	}
	return Provider{}, ErrNoProvider
}

// List returns every chat, newest first.
func (m *Manager) List() []Info {
	m.mu.Lock()
	out := make([]Info, 0, len(m.sessions))
	for _, s := range m.sessions {
		if s.quiet {
			continue
		}
		info := s.Info()
		// A list row needs none of these; the open chat reads them from its events. Slash
		// commands alone were about 9 KB a chat, 0.5 MB a list read over the relay.
		info.Models, info.Modes, info.Commands = nil, nil, nil
		out = append(out, info)
	}
	m.mu.Unlock()
	for i := range out {
		if len(out[i].AccountLimits) == 0 {
			out[i].AccountLimits = m.cachedLimits(out[i].Provider, out[i].Account)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	m.markChatAttention(out)
	return out
}

// Get returns a chat.
func (m *Manager) Get(id string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return s, nil
	}
	return nil, ErrNoSession
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Create starts a chat (or resumes an agent's saved session) and sends its first prompt.
func (m *Manager) Create(req CreateRequest) (Info, error) {
	if err := m.denyProviderRun(); err != nil {
		return Info{}, err
	}
	if req.Plan != nil {
		if err := m.checkPlan(&req); err != nil {
			return Info{}, err
		}
	}
	p, err := m.provider(req.Provider)
	if err != nil {
		return Info{}, err
	}
	req.Mode = m.yoloFor(p, req.Mode)
	env := m.Launcher.environ()
	id := newID()
	cwd := strings.TrimSpace(req.Cwd)
	quick := req.Quick || cwd == quickChatSentinel
	if !req.quiet && req.Resume == "" && (quick || cwd == "" || isHomeDir(cwd, env)) {
		quick = true
		qdir, qerr := createQuickChatDir(env, id)
		if qerr != nil {
			return Info{}, qerr
		}
		cwd = qdir
	} else if cwd == "" {
		cwd = envValue(env, "HOME")
	}
	if !quick && isQuickChatDir(cwd, env) {
		quick = true
	}
	if quick && isQuickChatDir(cwd, env) {
		if qerr := ensureQuickChatDir(cwd, env); qerr != nil {
			return Info{}, fmt.Errorf("%w: %v", ErrBadRequest, qerr)
		}
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return Info{}, fmt.Errorf("%w: folder %s does not exist", ErrBadRequest, cwd)
	}
	if !quick {
		if loan := m.folderLentTo(cwd); loan != nil {
			return Info{}, fmt.Errorf("%w: folder is currently lent to %s — return it before working here", ErrBusy, firstNonEmpty(loan.PeerName, loan.Peer))
		}
	}
	if len(p.Command) == 0 || m.Launcher.lookPath(p.Command[0]) == "" {
		return Info{}, &NotInstalledError{Name: p.Name, Program: strings.Join(p.Command, " ")}
	}
	if req.Resume != "" {
		// One Covey chat per saved session.
		m.mu.Lock()
		for _, s := range m.sessions {
			info := s.Info()
			if info.Provider == p.ID && info.NativeID == req.Resume {
				m.mu.Unlock()
				if req.Prompt != "" {
					m.noteOperator(s, req.origin)
					if err := m.Prompt(info.ID, req.Prompt); err != nil {
						return Info{}, err
					}
				}
				return s.Info(), nil
			}
		}
		m.mu.Unlock()
	}
	if err := checkLoopSettings(&req.LoopPrompt, &req.LoopAlert, req.RetryLimit, &req.RetryAlert); err != nil {
		return Info{}, err
	}
	switch req.Interaction {
	case "", ModeAttended, ModeUnattended:
	default:
		return Info{}, fmt.Errorf("%w: interaction is attended, unattended or empty", ErrBadRequest)
	}
	if req.Account != "" {
		if m.login(p.ID, req.Account) == nil && m.borrowed(p.ID, req.Account) == nil && !m.isCoveySignin(p.ID, req.Account) {
			return Info{}, fmt.Errorf("%w: %s has no sign-in %q on this device", ErrBadRequest, p.Name, req.Account)
		}
	}
	if err := m.checkNotLent(p.ID, req.Account); err != nil {
		return Info{}, err
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = titleFrom(req.Prompt)
	}
	worktree := ""
	if req.Worktree && req.Resume == "" && !quick {
		wt, err := makeWorktree(cwd, id)
		if err != nil {
			return Info{}, err
		}
		cwd, worktree = wt, wt
	}
	now := nowMS()
	ws := strings.TrimSpace(req.Workspace)
	if ws == "" {
		ws = m.folderWorkspace(cwd)
		if ws == "" {
			ws = InferWorkspace(cwd, m.Workspaces())
		}
	} else {
		m.EnsureWorkspace(ws)
	}
	info := Info{ID: id, Provider: p.ID, ProviderName: p.Name, Title: title, Cwd: cwd, Quick: quick,
		Model: req.Model, Mode: req.Mode, Effort: req.Effort, NativeID: req.Resume,
		Status: StatusStarting, Created: now, Updated: now, Account: req.Account, Group: req.Group, Workspace: ws,
		Worktree: worktree, Loop: req.Loop, Interaction: req.Interaction, CPU: req.cpu, Failover: req.Failover || req.Plan != nil, WaitQuota: req.WaitQuota, Plan: req.Plan, From: req.from, Origin: req.origin, AlertsTo: req.alertsTo, AlertsSet: req.alertsSet,
		LoopPrompt: strings.TrimSpace(req.LoopPrompt), LoopAlert: req.LoopAlert, RetryLimit: req.RetryLimit, RetryAlert: req.RetryAlert}
	if req.parent != "" {
		info.Parent = req.parent
		info.RequestScope = "chat:" + id // its own list, not the owner's requests in the project
		if err := copyChildFiles(req.files, cwd); err != nil {
			_ = os.RemoveAll(cwd) // the private folder made above
			return Info{}, err
		}
	}
	if !req.quiet {
		if parent, err := m.Get(req.parent); req.parent != "" && err == nil {
			// Its questions go to whoever operates the chat that started it.
			pi := parent.Info()
			info.Origin, info.Operator, info.OperatorAt = pi.Origin, pi.Operator, pi.OperatorAt
			info.AlertsTo, info.AlertsSet = slices.Clone(pi.AlertsTo), pi.AlertsSet
		} else if req.from == "" {
			// Whoever starts the chat operates it until someone else sends a message.
			info.Operator, info.OperatorAt = req.origin, now
		} else if old, err := m.Get(req.from); err == nil {
			// Carry the operating device across handoffs; OperatorTold stays empty so the new agent is told once.
			oi := old.Info()
			if oi.OperatorAt != 0 {
				info.Operator, info.OperatorAt = oi.Operator, oi.OperatorAt
			} else {
				info.Operator, info.OperatorAt = req.origin, now
			}
		} else {
			info.Operator, info.OperatorAt = req.origin, now
		}
	}
	// Settings the request leaves out come from those the owner last kept for new chats.
	d := m.Settings().Loop
	info.LoopPrompt = firstNonEmpty(info.LoopPrompt, d.Prompt)
	info.LoopAlert = firstNonEmpty(info.LoopAlert, d.Alert)
	info.RetryAlert = firstNonEmpty(info.RetryAlert, d.RetryAlert)
	if info.RetryLimit == nil {
		info.RetryLimit = d.RetryLimit
	}
	if req.from != "" && projectChatDir(info) == "" {
		if old, err := m.Get(req.from); err == nil {
			info.RequestScope = requestScope(old.Info())
		}
	}
	info.AccountLimits = m.cachedLimits(info.Provider, info.Account)
	s := newSession(m, info)
	s.quiet = req.quiet
	if req.Resume != "" && p.Protocol == ProtoClaude {
		importClaudeHistory(s, envValue(m.Launcher.environ(), "HOME"))
	}
	text := strings.TrimRight(req.Prompt, " \n\t")
	if strings.TrimSpace(text) != "" {
		// The chat exists for the owner even when the sign-in or the agent cannot start.
		s.upsert(Item{ID: openingPromptID(info.ID), Kind: KindUser, Text: text})
		s.promptGen = 1
		s.childPending = time.Now()
		if err := s.save(); err != nil {
			return Info{}, fmt.Errorf("could not save the first message: %w", err)
		}
	} else {
		text = ""
	}
	m.registerChat(s)
	if req.HubTicket != "" {
		m.claimTicket(s, req.HubTicket, req.origin)
	}
	m.saveSoon(s)
	go func() {
		if err := m.ensureLive(s); err != nil || text == "" {
			return
		}
		if err := m.checkPromptTarget(s); err != nil {
			s.fail(err)
			return
		}
		m.deliver(s, m.childIntro(s.Info())+text+m.operatorNote(s, text)+m.requestNote(s, text))
	}()
	return s.Info(), nil
}

func titleFrom(prompt string) string {
	t := strings.TrimSpace(prompt)
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i]
	}
	if r := []rune(t); len(r) > 64 {
		t = string(r[:63]) + "…"
	}
	if t == "" {
		t = "New chat"
	}
	return t
}

// ensureLive starts the chat's agent process when it has none.
func (m *Manager) ensureLive(s *Session) error {
	s.busy.Lock()
	defer s.busy.Unlock()
	return m.ensureLiveLocked(s)
}

func (m *Manager) ensureLiveLocked(s *Session) error {
	s.mu.Lock()
	if s.drv != nil {
		select {
		case <-s.drv.done():
		default:
			s.mu.Unlock()
			return nil
		}
	}
	info := s.info
	s.mu.Unlock()
	p, err := m.provider(info.Provider)
	if err != nil {
		s.fail(err)
		return err
	}
	env := m.Launcher.environ()
	if info.Quick || isQuickChatDir(info.Cwd, env) {
		if strings.TrimSpace(info.Cwd) == "" {
			qdir, qerr := createQuickChatDir(env, info.ID)
			if qerr != nil {
				s.fail(qerr)
				return qerr
			}
			info.Cwd = qdir
			s.updateQuiet(func(i *Info) { i.Cwd = qdir })
		} else if err := ensureQuickChatDir(info.Cwd, env); err != nil {
			s.fail(err)
			return err
		}
	}
	if info.Cwd != "" {
		if st, err := os.Stat(info.Cwd); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				err = fmt.Errorf("folder %s does not exist", info.Cwd)
			}
			s.fail(err)
			return err
		} else if !st.IsDir() {
			err := fmt.Errorf("%s is not a folder", info.Cwd)
			s.fail(err)
			return err
		}
	}
	m.refreshCompactLimit(s) // the sign-in may have changed since
	s.setStatus(StatusStarting, "Starting "+p.Name)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := m.reacquireChatSeat(ctx, p.ID, info.Account); err != nil {
		s.fail(err)
		return err
	}
	ap, release, err := m.prepareAccount(ctx, p, info.Account)
	if err != nil {
		s.fail(err)
		return err
	}
	// The agent can reach its own chat: `covey chat loop-done` reads this.
	ap.Env = withEnv(ap.Env, map[string]string{"COVEY_CHAT_ID": info.ID})
	if p.Protocol == ProtoClaude {
		// The claude.ai account's connectors bring hundreds of tools into every chat; a project
		// that needs them has them on.
		on := slices.Contains(mcpgate.ProjectServers(m.mcpOptions().Hub, ProjectFolder(info.Cwd)), mcpgate.Connectors)
		ap.Env["ENABLE_CLAUDEAI_MCP_SERVERS"] = strconv.FormatBool(on)
	}
	if secrets := m.projectSecretsEnv(info.Cwd); secrets != "" {
		ap.Env["COVEY_PROJECT_SECRETS"] = secrets
	}
	var d driver
	switch p.Protocol {
	case ProtoClaude:
		d = newClaudeDriver(m, s, ap)
	case ProtoCodex:
		d = newCodexDriver(m, s, ap)
	default:
		d = newACPDriver(m, s, ap)
	}
	err = d.start(ctx)
	release()
	go m.applyCPU(s, chatprocs.Scan)
	if err != nil {
		d.stop()
		ap.finish()
		s.fail(err)
		return err
	}
	go func() {
		<-d.done()
		ap.finish()
	}()
	s.mu.Lock()
	s.drv = d
	s.mu.Unlock()
	// Starting the agent is not activity by itself; the prompt that follows is.
	s.updateQuiet(func(i *Info) {
		i.Live = true
		i.Terminal = terminalCommand(ap, i.NativeID)
		if i.Status == StatusStarting {
			i.Status, i.Activity = StatusIdle, ""
		}
	})
	go func() {
		<-d.done()
		s.mu.Lock()
		current := s.drv == d
		if current {
			s.drv = nil
		}
		s.mu.Unlock()
		if !current {
			return
		}
		if st := s.Info().Status; st == StatusWorking || st == StatusWaiting || st == StatusStarting {
			s.closeOpenRequests("cancelled")
		} else {
			s.closeOpenDriverRequests("cancelled")
		}
		s.endRunning()
		s.finishStreaming()
		if g, ok := d.(gatherer); ok {
			for _, id := range g.dropPending() {
				s.modify(id, func(it *Item) { it.Queued = false })
			}
		}
		why := "the agent process exited"
		if r, ok := d.(exitReasoner); ok && r.exitReason() != "" {
			why += " (" + r.exitReason() + ")"
		}
		lost := s.noteLostWork(why)
		// An agent that exits while idle only goes to sleep; one that dies mid-turn is news.
		upd := s.updateQuiet
		if st := s.Info().Status; st == StatusWorking || st == StatusWaiting || st == StatusStarting {
			upd = s.update
		}
		upd(func(i *Info) {
			i.Live, i.ActiveMode = false, ""
			if i.Status == StatusWorking || i.Status == StatusWaiting || i.Status == StatusStarting {
				i.Status, i.Error = StatusError, "The agent stopped unexpectedly."
			} else if i.Status != StatusError {
				i.Status = StatusSleeping
			}
			i.Activity, i.TurnStarted = "", 0
		})
		if lost {
			m.alertLost(s)
		}
	}()
	return nil
}

func (s *Session) fail(err error) {
	s.upsert(Item{ID: "err-" + newID(), Kind: KindError, Text: err.Error()})
	s.update(func(i *Info) {
		i.Status, i.Error, i.Activity, i.TurnStarted = StatusError, err.Error(), "", 0
	})
}

// lastErrorIs reports whether the last item already shows text as an error.
// A reply with the same text (Claude repeats its error as the turn's answer)
// becomes that error.
func (s *Session) lastErrorIs(text string) bool {
	s.mu.Lock()
	n := len(s.items)
	if n == 0 {
		s.mu.Unlock()
		return false
	}
	last := s.items[n-1]
	prev := strings.TrimSpace(last.Text)
	if prev == "" || !strings.HasPrefix(text, prev) {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	if last.Kind == KindError {
		return last.Text == text
	}
	if last.Kind == KindText {
		s.modify(last.ID, func(it *Item) { it.Kind = KindError; it.Text = text })
		return true
	}
	return false
}

func (s *Session) stopDriver() { s.stopDriverWhy("the chat's agent was stopped", false) }

// stopDriverWhy ends the agent process. Background tasks it still runs are recorded as lost
// work (why), and the owner hears about it when alert is set.
func (s *Session) stopDriverWhy(why string, alert bool) {
	if s.driver() != nil && s.noteLostWork(why) {
		if alert && s.m != nil {
			defer s.m.alertLost(s)
		} else {
			// The owner (or Covey on their request) stopped it: nothing to announce.
			s.update(func(i *Info) {
				if i.LostWork != nil {
					i.LostWork.Alerted = true
				}
			})
		}
	}
	s.mu.Lock()
	d := s.drv
	s.drv = nil
	s.mu.Unlock()
	if d == nil {
		if s.Info().Live {
			s.update(func(i *Info) {
				i.Live = false
				if i.Status != StatusError {
					i.Status = StatusSleeping
				}
			})
		}
		return
	}
	d.stop()
	s.closeOpenRequests("cancelled")
	s.endRunning()
	s.finishStreaming()
	upd := s.updateQuiet
	if s.Info().busy() {
		upd = s.update // stopping a turn is news
	}
	upd(func(i *Info) {
		i.Live = false
		if i.Status != StatusError {
			i.Status = StatusSleeping
		}
		i.Activity, i.TurnStarted = "", 0
	})
}

func (s *Session) driver() driver {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.drv
}

// Prompt sends the owner's message; the agent starts (or resumes) first when needed.
func (m *Manager) Prompt(id, text string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	return m.prompt(s, strings.TrimRight(text, " \n\t"), nil, false, false)
}

// checkPromptTarget prevents a turn from writing to a session or folder in use elsewhere.
func (m *Manager) checkPromptTarget(s *Session) error {
	if c := m.cliOpen(s.Info(), m.CLISessions()); c != nil {
		// Two agent processes would write the same saved session.
		return fmt.Errorf("%w: this chat is open in a terminal (%s); close it there first", ErrBusy, c.ProviderName)
	}
	if loan := m.folderLentTo(s.Info().Cwd); loan != nil {
		return fmt.Errorf("%w: this folder is currently lent to %s — return it before continuing here", ErrBusy, firstNonEmpty(loan.PeerName, loan.Peer))
	}
	return nil
}

// prompt shows the owner's message (with its attached files) and hands it to the agent.
// ownerPrompt is true when the owner directly sent this message (from the app, CLI or
// notification reply), rather than an automated Covey continuation.
func (m *Manager) prompt(s *Session, text string, files []Attachment, now, ownerPrompt bool) error {
	if strings.TrimSpace(text) == "" && len(files) == 0 {
		return fmt.Errorf("%w: empty message", ErrBadRequest)
	}
	if m.stopping.Load() {
		// An agent started now would die with this process and the message would be lost.
		return fmt.Errorf("%w: Covey's agent is restarting; send the message again in a moment", ErrBusy)
	}
	if err := m.checkPromptTarget(s); err != nil {
		return err
	}
	wasBusy := s.Info().busy() || s.Info().Status == StatusStarting
	id := "u-" + newID()
	s.upsert(Item{ID: id, Kind: KindUser, Text: text, Files: files})
	m.resolved(s)
	if ownerPrompt && !wasBusy && s.openRequests() == 0 {
		m.answerBlockedFromPrompt(s, text)
	}
	s.mu.Lock()
	s.promptGen++
	s.mu.Unlock()
	s.update(func(i *Info) {
		if i.Title == "" || i.Title == "New chat" {
			if strings.TrimSpace(text) != "" {
				i.Title = titleFrom(text)
			} else {
				i.Title = titleFrom(files[0].Name)
			}
		}
		i.Unread = false
		i.Stuck = nil // the owner has seen it and answered
	})
	if s.Info().busy() && s.driver() != nil {
		// The agent is working: steer the turn or queue the message (see sendLive).
		go m.sendLive(s, queuedMsg{text: text, files: files, item: id}, now)
		return nil
	}
	if s.driver() != nil && m.compactBeforePrompt(s, queuedMsg{text: text, files: files, item: id}) {
		return nil
	}
	// The note may ask the operating device its OS, so it is worked out off the request.
	go func() { m.deliver(s, attachedText(text, files)+m.operatorNote(s, text)+m.requestNote(s, text)) }()
	return nil
}

// noteCodexNextTurn says when a new mode takes effect in a running Codex turn: Codex fixes a
// turn's sandbox and approvals at turn/start (its app-server has no request to change them
// mid-turn, and its own /permissions also applies from the next turn), so the running turn
// keeps its permissions and is never interrupted for a mode change.
func (m *Manager) noteCodexNextTurn(s *Session, before Info) {
	after := s.Info()
	p, err := m.provider(after.Provider)
	if err != nil || p.Protocol != ProtoCodex || !after.busy() || s.driver() == nil {
		return
	}
	oldApproval, oldBox, _ := codexPolicy(firstNonEmpty(before.ActiveMode, before.Mode, "auto"))
	newApproval, newBox, _ := codexPolicy(firstNonEmpty(after.Mode, "auto"))
	if oldBox == newBox && oldApproval == newApproval {
		return
	}
	name := after.Mode
	for _, o := range after.Modes {
		if o.ID == after.Mode && o.Name != "" {
			name = o.Name
		}
	}
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Permissions change to " + name +
		" from Codex's next turn; this turn finishes with the permissions it started with."})
}

// Cancel stops the running turn. The agent's helpers and background shells go on (StopAll ends
// them too).
func (m *Manager) Cancel(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	d := s.driver()
	if d == nil {
		return nil
	}
	s.mu.Lock()
	s.cancelled = s.info.busy() // with no turn to end, the mark would stay for the next one
	s.mu.Unlock()
	m.resolved(s)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.interrupt(ctx)
}

// Answer replies to an open permission or question.
func (m *Manager) Answer(id string, a Answer) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	it, ok := s.item(a.Request)
	if !ok || it.Request == nil {
		return fmt.Errorf("%w: no such request", ErrBadRequest)
	}
	if it.Request.State != "open" {
		return fmt.Errorf("%w: already answered", ErrBadRequest)
	}
	if strings.HasPrefix(a.Request, askPrefix) {
		return m.answerAsk(s, a) // Covey's own question: no agent waits on the driver
	}
	d := s.driver()
	if d == nil {
		return fmt.Errorf("%w: the agent is not running", ErrBadRequest)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := d.answer(ctx, a); err != nil {
		return err
	}
	answer := answerSummary(*it.Request, a)
	s.modify(a.Request, func(it *Item) {
		it.Request.State = answeredState(*it.Request, answer)
		it.Request.Answer = answer
	})
	if !a.automatic {
		_ = m.clearTrackedQuestion(s, it.Request, answer)
	}
	m.resolved(s)
	if s.openRequests() == 0 {
		s.mu.Lock()
		waiting := s.info.Status == StatusWaiting
		s.mu.Unlock()
		if waiting {
			s.setStatus(StatusWorking, "Working")
			go m.steerQueued(s)
		}
	}
	return nil
}

func answerSummary(r Request, a Answer) string {
	if a.Choice != "" {
		for _, c := range r.Choices {
			if c.ID == a.Choice {
				return c.Label
			}
		}
		return a.Choice
	}
	var parts []string
	for _, q := range r.Questions {
		if v := a.Answers[q.ID]; len(v) > 0 {
			parts = append(parts, strings.Join(v, ", "))
		}
	}
	if len(parts) == 0 && a.Text != "" {
		return a.Text
	}
	return strings.Join(parts, " · ")
}

// openRequest shows a request and, in Covey's YOLO mode, approves permissions at once.
func (m *Manager) openRequest(s *Session, it Item) {
	it.Kind = KindRequest
	it.Request.State = "open"
	info := s.Info()
	if it.Request.Kind == RequestQuestion && it.Request.tracked.id == 0 && len(it.Request.Questions) == 1 {
		if tracked, err := m.trackedQuestion(info, it.Request.Questions[0].Question, 0); err == nil {
			it.Request.tracked = tracked
		}
	}
	mode := m.interaction(info)
	it.Request.AnswerAt = m.answerDeadline(it.Request, mode)
	s.upsert(it)
	// YOLO approves without asking (owner rule 2026-12-18), attended or not: Covey's own and
	// the agent's (bypassPermissions, …), whose safety checks still send some commands here
	// (Claude Code on a command it cannot parse). A confirmation an MCP server asks of the
	// owner (requireOwner) is not a permission and still waits for them.
	permissions := firstNonEmpty(info.ActiveMode, info.Mode)
	yolo := !it.Request.requireOwner && it.Request.Kind == RequestPermission &&
		(permissions == CoveyYOLO || permissions != "" && permissions == providerYOLO(info.Provider, m))
	if yolo {
		if m.permitNow(s, it, "YOLO mode") {
			return
		}
	}
	s.setStatus(StatusWaiting, "Waiting for you")
	unattended := (it.Request.Kind == RequestQuestion || yolo) && mode == ModeUnattended
	if m.OnAttention != nil && !unattended && !s.quiet {
		a := Attention{Info: s.Info(), Title: it.Request.Title, Body: it.Request.Detail, Waiting: true, Request: it.Request.Kind,
			RequestID: it.ID, Choices: it.Request.Choices, Questions: it.Request.Questions}
		if it.Request.requireOwner {
			a.Body, a.RequestID = "Open the chat to review the tool request.", ""
		}
		m.attention(s, a)
	}
	m.autoAnswer(s, it)
}

// hereWindow is how long a request from a Covey window in front counts as the owner being here.
// Kept longer than the 25 s chat long-poll so an open local chat never drops out of "here" mid-poll.
const hereWindow = 35 * time.Second

// NoteHere records that a Covey window in front on this device used the chat API.
func (m *Manager) NoteHere() {
	m.hereMu.Lock()
	m.hereAt = time.Now()
	m.hereMu.Unlock()
}

func (m *Manager) here() bool {
	m.hereMu.Lock()
	defer m.hereMu.Unlock()
	return time.Since(m.hereAt) < hereWindow
}

// attention tells the owner about a chat: nowhere while a client in front shows it, on this
// device only while the owner uses Covey here, and otherwise also on the owner's other devices.
func (m *Manager) attention(s *Session, a Attention) {
	if a.Info.Parent != "" {
		if p, err := m.Get(a.Info.Parent); err == nil {
			a.Info.ProviderName += " for “" + clipN(p.Info().Title, 40) + "”"
		}
	}
	a.Watched = s.watched()
	a.Here = m.here()
	operator := a.OperatorTarget()
	away := a.Request == "secret" || operator != "" || !a.Watched && !a.Here
	if !away {
		// An older alert on the other devices no longer says what the chat is doing.
		m.resolved(s)
	}
	s.mu.Lock()
	s.alertedAway = away
	s.alertedOperator = operator
	s.mu.Unlock()
	m.OnAttention(a)
}

// resolved takes an alert down on the owner's other devices (when alerted away) and
// always clears any local notification or tray attention entry for this chat.
func (m *Manager) resolved(s *Session) {
	s.mu.Lock()
	was, operator := s.alertedAway, s.alertedOperator
	s.alertedAway, s.alertedOperator, s.blockedAlertID = false, "", 0
	s.mu.Unlock()
	if s.quiet {
		return
	}
	if was && m.OnResolved != nil {
		info := s.Info()
		if operator != "" {
			info.Origin = operator
		}
		m.OnResolved(info)
		return
	}
	if m.OnLocalResolved != nil {
		m.OnLocalResolved(s.Info())
	}
}

func (m *Manager) resolvedLocal(s *Session) {
	if m.OnLocalResolved != nil && !s.quiet {
		m.OnLocalResolved(s.Info())
	}
}

// turnDone marks the end of a turn.
func (m *Manager) turnDone(s *Session, errText string) { m.turnEnded(s, errText, false) }

// gatherWait is how long a turn's end waits for the agent to start answering messages it read
// or was handed during the turn.
var gatherWait = 20 * time.Second

// turnEnded ends a turn. follow means the agent goes on with messages sent during the turn
// (Claude Code answers them in its next turn on its own), so the chat stays working.
func (m *Manager) turnEnded(s *Session, errText string, follow bool) {
	s.finishStreaming()
	resend := s.takeResend()
	if resend {
		errText = "" // the owner asked for the request again, so its failure is not news
	}
	s.mu.Lock()
	wasCancelled := s.cancelled
	s.mu.Unlock()
	if errText == "" && !wasCancelled {
		s.closeOpenDriverRequests("cancelled")
	} else {
		s.closeOpenRequests("cancelled")
	}
	openAsk := s.hasOpenAsk()
	openSecret := s.Info().SecretWait != nil
	if !m.hasActiveBlockedAlert(s) && !openAsk && !openSecret {
		m.resolvedLocal(s)
	}
	if errText != "" && !s.lastErrorIs(errText) {
		s.upsert(Item{ID: "err-" + newID(), Kind: KindError, Text: errText})
	}
	if g, ok := s.driver().(gatherer); ok && follow {
		s.setStatus(StatusWorking, "Reading your message")
		s.mu.Lock()
		s.cancelled = false
		s.mu.Unlock()
		go m.awaitFollowUp(s, g, g.progressCount(), errText)
		return
	}
	s.setStatus(StatusIdle, "")
	if resend && !wasCancelled {
		m.goOn(s)
		return
	}
	info := s.Info()
	s.mu.Lock()
	queued := len(s.queue) > 0
	s.mu.Unlock()
	// A loop that goes on, a queued message or a failover is not the end of the work, nor is a
	// turn that ends while the agent's background tasks run (Claude Code goes on when they
	// finish; setBackground alerts if it does not). A service error that Covey retries alerts
	// only once the retries run out.
	// A background chat's result is for the agent that started it (childChanged).
	quiet := s.quiet || info.Parent != "" || queued || (info.Loop && errText == "") || (info.Background > 0 && errText == "") ||
		(hasAutoSwitch(info) && (isLimitError(errText) || signInError(errText))) || (info.WaitQuota && isLimitError(errText)) || s.willRetry(errText) ||
		(errText == "" && (m.hasActiveBlockedAlert(s) || openAsk || openSecret))
	if m.OnAttention != nil && !quiet {
		body := "Finished"
		if errText != "" {
			body = errText
		}
		m.attention(s, Attention{Info: info, Title: info.Title, Body: body, Failed: errText != ""})
	}
	m.afterTurn(s, errText)
}

// awaitFollowUp ends the work after all if the agent does not go on with the messages it read.
func (m *Manager) awaitFollowUp(s *Session, g gatherer, progress int, errText string) {
	time.Sleep(gatherWait)
	if cur, _ := s.driver().(gatherer); cur != g || g.progressCount() != progress {
		return
	}
	if lost := g.dropPending(); len(lost) > 0 {
		for _, id := range lost {
			s.modify(id, func(it *Item) { it.Queued = false })
		}
		s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "The agent did not read the message sent while it worked. Send it again."})
	}
	if i := s.Info(); i.Status != StatusWorking || i.Activity != "Reading your message" {
		return
	}
	m.turnEnded(s, errText, false)
}

// Configure changes the model, mode or effort.
func (m *Manager) Configure(id string, req ConfigRequest) (Info, error) {
	s, err := m.Get(id)
	if err != nil {
		return Info{}, err
	}
	if req.Interaction != nil {
		switch *req.Interaction {
		case "", ModeAttended, ModeUnattended:
		default:
			return Info{}, fmt.Errorf("%w: interaction is attended, unattended or empty", ErrBadRequest)
		}
	}
	if req.CPU != nil {
		if err := m.setCPU(s, *req.CPU); err != nil {
			return Info{}, err
		}
	}
	apply := func(key string, v *string, set func(*Info, string)) error {
		if v == nil {
			return nil
		}
		if d := s.driver(); d != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			value := *v
			if key == "mode" && value == CoveyYOLO {
				value = ""
			}
			if value != "" {
				if err := d.configure(ctx, key, value); err != nil {
					return err
				}
			}
		}
		s.update(func(i *Info) { set(i, *v) })
		return nil
	}
	if err := apply("model", req.Model, func(i *Info, v string) {
		if i.Model != v {
			i.ResolvedModel, i.ModelSwitch = "", nil
			s.forgetFailuresLocked(i)
		}
		i.chosenModel() // picking the chosen model again leaves the one the agent switched to
		i.Model = v
	}); err != nil {
		return Info{}, err
	}
	if err := apply("effort", req.Effort, func(i *Info, v string) {
		if i.Effort != v {
			s.forgetFailuresLocked(i)
		}
		i.Effort = v
	}); err != nil {
		return Info{}, err
	}
	before := s.Info()
	if err := apply("mode", req.Mode, func(i *Info, v string) { i.Mode = v }); err != nil {
		return Info{}, err
	}
	if req.Mode != nil {
		m.noteCodexNextTurn(s, before)
	}
	if err := m.configureProjectChat(s, req); err != nil {
		return Info{}, err
	}
	if req.Failover != nil {
		s.update(func(i *Info) {
			i.Failover = *req.Failover
			if !waitsForQuota(*i) {
				i.QuotaWait, i.QuotaWhy = 0, ""
			}
		})
	}
	if req.WaitQuota != nil {
		s.update(func(i *Info) {
			i.WaitQuota = *req.WaitQuota
			if !waitsForQuota(*i) {
				i.QuotaWait, i.QuotaWhy = 0, ""
			}
		})
		if why := s.stoppedAtLimit(); *req.WaitQuota && why != "" {
			m.waitForQuota(s, why)
		}
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		s.update(func(i *Info) { i.Title = strings.TrimSpace(*req.Title) })
	}
	if err := checkLoopSettings(req.LoopPrompt, req.LoopAlert, req.RetryLimit, req.RetryAlert); err != nil {
		return Info{}, err
	}
	if req.LoopPrompt != nil || req.LoopAlert != nil || req.RetryLimit != nil || req.RetryAlert != nil {
		s.update(func(i *Info) {
			if req.LoopPrompt != nil {
				i.LoopPrompt = strings.TrimSpace(*req.LoopPrompt)
			}
			if req.LoopAlert != nil {
				i.LoopAlert = *req.LoopAlert
			}
			if req.RetryLimit != nil {
				n := *req.RetryLimit
				i.RetryLimit = &n
			}
			if req.RetryAlert != nil {
				i.RetryAlert = *req.RetryAlert
			}
		})
		if req.Remember {
			// Only the section being saved (loop or retries) becomes the default.
			info := s.Info()
			set := m.Settings()
			if req.LoopPrompt != nil || req.LoopAlert != nil {
				set.Loop.Prompt, set.Loop.Alert = info.LoopPrompt, info.LoopAlert
			}
			if req.RetryLimit != nil || req.RetryAlert != nil {
				set.Loop.RetryLimit, set.Loop.RetryAlert = info.RetryLimit, info.RetryAlert
			}
			if err := m.SaveSettings(set); err != nil {
				return Info{}, err
			}
		}
	}
	if req.CompactAt != nil {
		v := *req.CompactAt
		if v < 0 || v > 100 {
			return Info{}, fmt.Errorf("%w: compact_at is a percentage", ErrBadRequest)
		}
		s.update(func(i *Info) { i.CompactAt = v })
	}
	if req.CompactNext != nil {
		v := *req.CompactNext
		if v && !m.canCompact(s) {
			return Info{}, fmt.Errorf("%w: this agent cannot compact its context", ErrBadRequest)
		}
		s.update(func(i *Info) { i.CompactNext = v })
	}
	if req.CompactTokens != nil {
		v := *req.CompactTokens
		if err := checkCompactTokens(v, true); err != nil {
			return Info{}, err
		}
		if v != 0 && !m.canCompact(s) {
			return Info{}, fmt.Errorf("%w: this agent cannot compact its context", ErrBadRequest)
		}
		s.update(func(i *Info) { i.CompactTokens = v })
		m.refreshCompactLimit(s)
	}
	if req.Loop != nil {
		s.mu.Lock()
		s.loopQuiet, s.loopSent, s.loopTimes = 0, 0, nil
		s.mu.Unlock()
		s.update(func(i *Info) {
			i.Loop, i.LoopNote = *req.Loop, ""
			if !waitsForQuota(*i) {
				i.QuotaWait, i.QuotaWhy = 0, ""
			}
		})
	}
	if req.Workspace != nil {
		ws := strings.TrimSpace(*req.Workspace)
		if ws != "" {
			m.EnsureWorkspace(ws)
		}
		s.update(func(i *Info) { i.Workspace = ws })
	}
	if req.Plan != nil {
		if err := m.setPlan(s, req.Plan); err != nil {
			return Info{}, err
		}
	}
	if req.Switch != nil {
		return m.switchTarget(s, *req.Switch)
	}
	// A plan that no longer includes the sign-in the chat runs on moves the chat off it now.
	if req.Plan != nil {
		if t, ok := m.planMoveTarget(s); ok {
			return m.switchTarget(s, t)
		}
	}
	// Loop mode starts only once the chat is known to stay: a move reads quotas first, and a
	// loop started earlier would send "continue" to the sign-in the owner just unticked.
	if req.Loop != nil && *req.Loop {
		if info := s.Info(); info.Next == "" && !info.busy() && info.Status != StatusStarting {
			go m.loopContinue(s)
		}
	}
	// Turning YOLO on approves what is already waiting.
	if req.Mode != nil && *req.Mode == CoveyYOLO {
		m.approveWaiting(s)
	}
	return s.Info(), nil
}

// HasWorking reports whether any chat has a live agent running a turn or an
// interactive account sign-in is waiting for the owner to finish in a browser.
func (m *Manager) HasWorking() bool {
	m.mu.Lock()
	for _, s := range m.sessions {
		info := s.Info()
		if info.Live && (info.Status == StatusWorking || info.Status == StatusWaiting || info.Background > 0) {
			m.mu.Unlock()
			return true
		}
	}
	m.mu.Unlock()
	return m.hasActiveLogin()
}

func (m *Manager) notifyActivity() {
	if m.OnActivity != nil {
		m.OnActivity()
	}
}

// Stop ends the chat's agent process; the chat stays and resumes on the next message.
// Any credential unlock for this chat stays open until explicit Lock or Covey agent restart.
func (m *Manager) Stop(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	s.stopDriver()
	m.resolved(s)
	return nil
}

// Start starts the chat's agent without a prompt (to load models or answer later).
func (m *Manager) Start(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	go func() { _ = m.ensureLive(s) }()
	return nil
}

// MarkRead clears a chat's unread flag.
func (m *Manager) MarkRead(id string) {
	if s, err := m.Get(id); err == nil {
		s.mu.Lock()
		unread := s.info.Unread
		s.mu.Unlock()
		if unread {
			s.update(func(i *Info) { i.Unread = false })
		}
	}
}

// Delete forgets a chat in Covey. The agent's own saved session is kept.
func (m *Manager) Delete(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	for _, c := range m.children(id) {
		_ = m.Delete(c.Info().ID) // background chats go with the chat that started them
	}
	info := s.Info()
	s.stopDriver()
	m.resolved(s)
	m.endChatUnlock(s)
	if err := s.removeJournal(); err != nil {
		return err
	}
	env := m.Launcher.environ()
	cleanCwd := filepath.Clean(strings.TrimSpace(info.Cwd))
	isQuickDir := isQuickChatDir(cleanCwd, env)
	inUse := false
	m.mu.Lock()
	delete(m.sessions, id)
	if isQuickDir {
		for _, other := range m.sessions {
			if filepath.Clean(strings.TrimSpace(other.Info().Cwd)) == cleanCwd {
				inUse = true
				break
			}
		}
	}
	m.mu.Unlock()
	m.saveMu.Lock()
	delete(m.pending, s)
	m.saveMu.Unlock()
	if isQuickDir && !inUse {
		_ = os.RemoveAll(cleanCwd)
	}
	if info.Parent != "" {
		m.countChildren(info.Parent)
	}
	return nil
}
