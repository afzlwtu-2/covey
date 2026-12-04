package agents

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Alert is a user-facing event for Covey's notifier (approval, done, failed).
type Alert struct {
	Source    string
	Kind      string
	Title     string
	Body      string
	SessionID string
}

type Options struct {
	// StateDir is Covey's state directory; sessions live under StateDir/agents/sessions.
	StateDir string
	// Env returns the launch environment for agents (PATH decides what is installed).
	// Default: DesktopLaunchEnv.
	Env func() []string
	// Alert is called (on its own goroutine) for approvals and finished or failed turns.
	Alert func(Alert)
	// Providers overrides the registry (tests).
	Providers     []Provider
	ClientVersion string
	// DefaultEnabled is whether agents are on before the user decides (settings.json).
	DefaultEnabled bool
	// GOOS and GOARCH override the runtime values for install plans (tests).
	GOOS   string
	GOARCH string
	// NodeDist is the Node.js download root; default https://nodejs.org/dist (tests).
	NodeDist string
	// RunStep overrides running install commands (tests).
	RunStep func(ctx context.Context, st InstallStep, env []string, log io.Writer) error
}

type providerObservation struct {
	ProtocolVersion int         `json:"protocolVersion,omitempty"`
	AuthRequired    bool        `json:"authRequired,omitempty"`
	AuthMethods     []string    `json:"authMethods,omitempty"`
	ModesKnown      bool        `json:"modesKnown,omitempty"`
	Modes           []acpMode   `json:"modes,omitempty"`
	Models          []NamedItem `json:"models,omitempty"`
	At              string      `json:"at,omitempty"`
}

// Manager owns every agent session of this daemon; agent processes are its children.
type Manager struct {
	opts    Options
	reg     *Registry
	ctx     context.Context
	cancel  context.CancelFunc
	closing atomic.Bool
	// workers counts session workers, so Close returns only after the last one stops writing.
	workers   sync.WaitGroup
	workersMu sync.Mutex
	slots     chan struct{}

	mu       sync.Mutex
	sessions map[string]*Session
	observed map[string]providerObservation
	versions versionCache
	external externalCache

	listMu    sync.Mutex
	listSubs  map[*subscriber]struct{}
	listSeq   int64
	listDirty chan struct{}

	installState
}

func (m *Manager) sessionsDir() string { return filepath.Join(m.opts.StateDir, "agents", "sessions") }

// NewManager loads session history. Sessions the agent can reload come back idle (resumed with
// session/load on the next prompt); others show as ended.
func NewManager(opts Options) (*Manager, error) {
	if opts.Providers == nil {
		opts.Providers = DefaultProviders
	}
	if opts.Env == nil {
		opts.Env = DesktopLaunchEnv
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{opts: opts, reg: OpenRegistry(opts.StateDir), ctx: ctx, cancel: cancel, slots: make(chan struct{}, maxLiveSessions),
		sessions: map[string]*Session{}, observed: map[string]providerObservation{},
		listSubs: map[*subscriber]struct{}{}, listDirty: make(chan struct{}, 1)}
	m.jobs = map[string]*InstallJob{}
	if err := os.MkdirAll(m.sessionsDir(), 0o700); err != nil {
		cancel()
		return nil, err
	}
	if raw, err := os.ReadFile(filepath.Join(opts.StateDir, "agents", "providers.json")); err == nil {
		_ = json.Unmarshal(raw, &m.observed)
	}
	entries, _ := os.ReadDir(m.sessionsDir())
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(m.sessionsDir(), e.Name())
		raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			continue
		}
		var meta sessionMeta
		if json.Unmarshal(raw, &meta) != nil || meta.ID != e.Name() {
			continue
		}
		prov, ok := m.provider(meta.ProviderID)
		if !ok {
			prov = Provider{ID: meta.ProviderID, Label: meta.ProviderID, Command: meta.ProviderID}
		}
		if meta.Status != "ended" {
			if meta.LoadSession && meta.AcpSessionID != "" {
				meta.Status = "idle"
			} else {
				meta.Status = "ended"
			}
		}
		s := m.newSession(dir, prov, meta)
		s.persistMetaLocked()
		m.sessions[meta.ID] = s
	}
	go m.listLoop()
	return m, nil
}

// Registry lists the other agents (outside Covey's own sessions) that may raise alerts.
func (m *Manager) Registry() *Registry { return m.reg }

func (m *Manager) newSession(dir string, prov Provider, meta sessionMeta) *Session {
	return &Session{m: m, dir: dir, prov: prov, meta: meta, index: map[string]int{}, itemSeq: map[string]int64{},
		lastPersist: map[string]time.Time{}, dirty: map[string]bool{}, subs: map[*subscriber]struct{}{},
		perms: map[string]*pendingPerm{}, curText: map[string]string{}, curMsg: map[string]string{}}
}

func (m *Manager) provider(id string) (Provider, bool) {
	for _, p := range m.opts.Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// Home is the default directory for new sessions and the directory picker.
func (m *Manager) Home() string {
	if h := envValue(m.launchEnv(), "HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func (m *Manager) acquire() bool {
	if m.closing.Load() {
		return false
	}
	select {
	case m.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (m *Manager) release() {
	select {
	case <-m.slots:
	default:
	}
}

// Close stops every agent gracefully (stdin closed, then SIGTERM, then SIGKILL).
func (m *Manager) Close() {
	if m.closing.Swap(true) {
		return
	}
	m.workersMu.Lock() // no worker is added after this
	m.workersMu.Unlock()
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range list {
		s.mu.Lock()
		p := s.proc
		if p != nil {
			s.stopping = true
			s.cancelPermsLocked()
			if s.meta.LoadSession && s.meta.AcpSessionID != "" {
				s.meta.Status = "idle"
			} else {
				s.meta.Status = "ended"
			}
			s.persistMetaLocked()
		}
		s.mu.Unlock()
		if p != nil {
			wg.Add(1)
			go func() { defer wg.Done(); stopProc(p) }()
		}
	}
	wg.Wait()
	m.cancel()
	m.workers.Wait()
	for _, s := range list {
		s.mu.Lock()
		for sub := range s.subs {
			close(sub.ch)
			delete(s.subs, sub)
		}
		s.jr.close()
		s.mu.Unlock()
	}
	m.listMu.Lock()
	for sub := range m.listSubs {
		close(sub.ch)
		delete(m.listSubs, sub)
	}
	m.listMu.Unlock()
}

func (m *Manager) session(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// List returns session summaries, newest first.
func (m *Manager) List() []Summary {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	out := make([]Summary, 0, len(list))
	for _, s := range list {
		out = append(out, s.Summary())
	}
	slices.SortFunc(out, func(a, b Summary) int { return strings.Compare(b.UpdatedAt, a.UpdatedAt) })
	return out
}

type CreateRequest struct {
	ProviderID string `json:"providerId"`
	Cwd        string `json:"cwd"`
	Prompt     string `json:"prompt"`
	Model      string `json:"model"`
	Mode       string `json:"mode"`
	// Resume continues a session the agent keeps outside Covey (see ExternalSessions): its
	// ACP session id. Title names the thread.
	Resume string `json:"resume,omitempty"`
	Title  string `json:"title,omitempty"`
}

// Create starts a session; the agent process starts in the background and the first prompt
// follows as soon as the ACP session is open.
func (m *Manager) Create(req CreateRequest) (string, error) {
	prov, ok := m.provider(req.ProviderID)
	if !ok {
		return "", errf(400, "unknown_provider", "unknown agent %q", req.ProviderID)
	}
	if req.Mode != "" && !validUIMode(req.Mode) {
		return "", errf(400, "invalid_mode", "mode must be one of %s", strings.Join(UIModes, ", "))
	}
	if len(req.Prompt) > maxPromptBytes {
		return "", errf(413, "prompt_too_large", "prompts are limited to %d KiB", maxPromptBytes>>10)
	}
	if len(req.Model) > 256 {
		return "", errf(400, "invalid_model", "model id too long")
	}
	cwd := req.Cwd
	if cwd == "" {
		cwd = m.Home()
	}
	if !filepath.IsAbs(cwd) {
		return "", errf(400, "invalid_cwd", "the working directory must be an absolute path")
	}
	cwd = filepath.Clean(cwd)
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return "", errf(400, "invalid_cwd", "the working directory does not exist")
	}
	settings := m.loadSettings()
	if !m.agentsEnabled(settings) {
		return "", errf(409, "agents_off", "agents are turned off on this device")
	}
	installed := lookPathIn(prov.Command, m.launchEnv()) != ""
	if !installed {
		return "", errf(409, "provider_not_installed", "%s", installHint(prov))
	}
	if !providerEnabled(settings, prov.ID, installed) {
		return "", errf(409, "provider_off", "%s is switched off on this device", prov.Label)
	}
	if len(req.Resume) > 256 || len(req.Title) > 512 {
		return "", errf(400, "invalid_resume", "session id or title too long")
	}
	if req.Resume != "" {
		if existing := m.threadFor(prov.ID, req.Resume); existing != "" {
			return existing, nil // already continued here
		}
	}
	if !m.acquire() {
		return "", errTooMany
	}
	id := newID()
	dir := filepath.Join(m.sessionsDir(), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.release()
		return "", err
	}
	now := nowStamp()
	s := m.newSession(dir, prov, sessionMeta{ID: id, ProviderID: prov.ID, Cwd: cwd, Mode: req.Mode, Model: req.Model,
		Status: "running", CreatedAt: now, UpdatedAt: now,
		AcpSessionID: req.Resume, LoadSession: req.Resume != "", Replay: req.Resume != "", Title: strings.TrimSpace(req.Title)})
	s.slot = true
	s.desiredMode, s.desiredModel = req.Mode, req.Model
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.persistMetaLocked()
	s.mu.Unlock()
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	if strings.TrimSpace(req.Prompt) != "" {
		if err := s.enqueue(req.Prompt); err != nil {
			return id, err
		}
	} else {
		m.workersMu.Lock()
		defer m.workersMu.Unlock()
		if m.closing.Load() {
			return id, errf(503, "closing", "the agent host is shutting down")
		}
		m.workers.Add(1)
		go func() {
			defer m.workers.Done()
			if err := s.ensureStarted(); err != nil {
				s.mu.Lock()
				if s.proc == nil && s.slot {
					s.slot = false
					m.release()
				}
				if !m.closing.Load() {
					s.noticeLocked(err.Error(), true)
					s.setStatusLocked("error")
				}
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			if s.meta.Status == "running" && !s.turnActive && len(s.queue) == 0 {
				s.setStatusLocked("idle")
			}
			s.mu.Unlock()
		}()
	}
	m.listChanged()
	return id, nil
}

// ---- providers ----

func (m *Manager) observeInit(id string, init acpInitializeResult) {
	m.updateObserved(id, func(o *providerObservation) {
		o.ProtocolVersion = init.ProtocolVersion
		o.AuthMethods = o.AuthMethods[:0]
		for _, a := range init.AuthMethods {
			o.AuthMethods = append(o.AuthMethods, a.Name)
		}
	})
}

func (m *Manager) observeAuth(id string, required bool) {
	m.updateObserved(id, func(o *providerObservation) { o.AuthRequired = required })
}

func (m *Manager) observeSession(id string, modes []acpMode, models []NamedItem) {
	m.updateObserved(id, func(o *providerObservation) {
		o.ModesKnown, o.Modes, o.Models = true, modes, models
	})
}

func (m *Manager) updateObserved(id string, f func(*providerObservation)) {
	m.mu.Lock()
	o := m.observed[id]
	f(&o)
	o.At = nowStamp()
	m.observed[id] = o
	b, _ := json.Marshal(m.observed)
	m.mu.Unlock()
	p := filepath.Join(m.opts.StateDir, "agents", "providers.json")
	tmp := p + ".tmp." + newID()[:6]
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// Providers reports the registry: installed (on the launch PATH), version, and what earlier
// sessions learned (protocol version, sign-in state, modes, models).
func (m *Manager) Providers(ctx context.Context) []ProviderInfo {
	env := m.launchEnv()
	settings := m.loadSettings()
	agentsOn := m.agentsEnabled(settings)
	out := make([]ProviderInfo, len(m.opts.Providers))
	var wg sync.WaitGroup
	for i, p := range m.opts.Providers {
		m.mu.Lock()
		obs := m.observed[p.ID]
		m.mu.Unlock()
		info := ProviderInfo{ID: p.ID, Label: p.Label, Modes: []NamedItem{}, Models: []NamedItem{}}
		bin := lookPathIn(p.Command, env)
		info.Installed = bin != ""
		info.Enabled = agentsOn && providerEnabled(settings, p.ID, info.Installed)
		info.ProtocolVersion = obs.ProtocolVersion
		switch {
		case !info.Installed:
			info.Message = installHint(p)
		case obs.AuthRequired:
			methods := make([]acpAuthMethod, 0, len(obs.AuthMethods))
			for _, n := range obs.AuthMethods {
				methods = append(methods, acpAuthMethod{Name: n})
			}
			info.Message = signInMessage(p, methods)
		default:
			info.Ready = true
		}
		for _, ui := range UIModes {
			if !obs.ModesKnown || exactModeFor(ui, obs.Modes) != "" {
				info.Modes = append(info.Modes, NamedItem{ID: ui, Label: uiModeLabels[ui]})
			}
		}
		if obs.Models != nil {
			info.Models = obs.Models
		}
		out[i] = info
		if bin != "" {
			wg.Add(1)
			go func(i int, bin string) {
				defer wg.Done()
				out[i].Version = m.versions.version(ctx, bin, env)
			}(i, bin)
		}
	}
	wg.Wait()
	return out
}

// ---- session-list stream ----

func (m *Manager) listChanged() {
	select {
	case m.listDirty <- struct{}{}:
	default:
	}
}

func (m *Manager) listFrameLocked() []byte {
	m.listSeq++
	b, _ := json.Marshal(map[string]any{"type": "sessions", "seq": m.listSeq, "sessions": m.List()})
	return b
}

func (m *Manager) listLoop() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.listDirty:
		}
		m.listMu.Lock()
		if len(m.listSubs) > 0 {
			b := m.listFrameLocked()
			for sub := range m.listSubs {
				select {
				case sub.ch <- b:
				default:
					close(sub.ch)
					delete(m.listSubs, sub)
				}
			}
		}
		m.listMu.Unlock()
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (m *Manager) subscribeList() ([]byte, *subscriber) {
	m.listMu.Lock()
	defer m.listMu.Unlock()
	sub := &subscriber{ch: make(chan []byte, 64)}
	m.listSubs[sub] = struct{}{}
	return m.listFrameLocked(), sub
}

func (m *Manager) unsubscribeList(sub *subscriber) {
	m.listMu.Lock()
	defer m.listMu.Unlock()
	if _, ok := m.listSubs[sub]; ok {
		delete(m.listSubs, sub)
		close(sub.ch)
	}
}

// ListProviders reports providers without loading sessions (for the CLI when no daemon runs).
func ListProviders(ctx context.Context, opts Options) []ProviderInfo {
	if opts.Providers == nil {
		opts.Providers = DefaultProviders
	}
	if opts.Env == nil {
		opts.Env = DesktopLaunchEnv
	}
	m := &Manager{opts: opts, observed: map[string]providerObservation{}}
	if raw, err := os.ReadFile(filepath.Join(opts.StateDir, "agents", "providers.json")); err == nil {
		_ = json.Unmarshal(raw, &m.observed)
	}
	return m.Providers(ctx)
}
