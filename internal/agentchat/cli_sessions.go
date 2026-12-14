// CLI sessions: agent CLIs (Claude Code, Codex, Qwen, Antigravity…) running in a terminal outside a Covey chat, started from `covey agents` or by hand, which the Covey MCP and `covey statusline` register so they share Covey's mode, sign-in limits, project locks and chat list.
package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/ring"
)

// CLIPrefix starts every CLI session ID: "cli-<pid>-<process start ticks>", which the MCP
// server and the statusline compute alike from the agent's process.
const CLIPrefix = "cli-"

// CLI session permissions.
const CLIYOLO = "yolo"

// CLISession is one agent CLI running in a terminal on this device.
type CLISession struct {
	ID           string `json:"id"`
	PID          int    `json:"pid"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name,omitempty"`
	// Account is the Covey sign-in it runs with ("" is the default one), AccountLabel what
	// the app shows for it.
	Account      string `json:"account,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	Cwd          string `json:"cwd,omitempty"`
	Title        string `json:"title,omitempty"`
	// Permissions is "yolo" when the agent runs without asking for approvals.
	Permissions string `json:"permissions,omitempty"`
	NativeID    string `json:"native_id,omitempty"`
	Transcript  string `json:"transcript,omitempty"`
	Model       string `json:"model,omitempty"`
	// Chat is the Covey chat this session continues (opened from the chat list in a terminal).
	Chat string `json:"chat,omitempty"`
	// Remote is the SSH client address when the terminal is an SSH login.
	Remote  string `json:"remote,omitempty"`
	Started int64  `json:"started"` // unix ms
	Seen    int64  `json:"seen"`    // unix ms of the last registration
}

// CLIRegister is what the MCP server or the statusline knows about its agent. Empty fields
// keep what an earlier registration said.
type CLIRegister struct {
	CLISession
	// ConfigDir is the agent's CLAUDE_CONFIG_DIR, CODEX_HOME or QWEN_HOME, which names the
	// Covey sign-in when Account is empty.
	ConfigDir string `json:"config_dir,omitempty"`
}

// CLIStatus is what a CLI session's statusline shows.
type CLIStatus struct {
	Session CLISession `json:"session"`
	Mode    string     `json:"mode"`
	Limits  []Limit    `json:"limits,omitempty"`
	// LimitsError says why the sign-in's limits are unknown.
	LimitsError string `json:"limits_error,omitempty"`
}

type cliRegistry struct {
	mu     sync.Mutex
	loaded bool
	list   map[string]*CLISession
}

// procStart is the process's start time in clock ticks (field 22 of /proc/PID/stat), "" when
// it is gone; with the PID it names one process for good.
func procStart(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return ""
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 {
		return ""
	}
	return f[19]
}

// CLIID is the CLI session ID of process pid, "" when it is not running.
func CLIID(pid int) string {
	st := procStart(pid)
	if st == "" {
		return ""
	}
	return CLIPrefix + strconv.Itoa(pid) + "-" + st
}

func cliAlive(s *CLISession) bool { return s.PID > 0 && CLIID(s.PID) == s.ID }

func (m *Manager) cliPath() string { return filepath.Join(m.State, "agentchat", "cli-sessions.json") }

// cliLocked loads the saved sessions once and drops ended ones; the caller holds m.cli.mu.
func (m *Manager) cliLocked() map[string]*CLISession {
	r := &m.cli
	if !r.loaded {
		r.loaded = true
		r.list = map[string]*CLISession{}
		if b, err := os.ReadFile(m.cliPath()); err == nil {
			var saved []*CLISession
			if json.Unmarshal(b, &saved) == nil {
				for _, s := range saved {
					if s != nil && strings.HasPrefix(s.ID, CLIPrefix) {
						r.list[s.ID] = s
					}
				}
			}
		}
	}
	gone := false
	for id, s := range r.list {
		if !cliAlive(s) {
			delete(r.list, id)
			gone = true
		}
	}
	if gone {
		m.saveCLILocked()
	}
	return r.list
}

func (m *Manager) saveCLILocked() {
	list := make([]*CLISession, 0, len(m.cli.list))
	for _, s := range m.cli.list {
		list = append(list, s)
	}
	b, err := json.Marshal(list)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(m.cliPath()), 0o700)
	tmp := m.cliPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, m.cliPath())
	}
}

// cliAccount names the Covey sign-in whose configuration folder is dir ("" for the default
// one or an unknown folder).
func (m *Manager) cliAccount(provider, dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	same := func(p string) bool {
		if p == "" {
			return false
		}
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		return p == dir
	}
	fam := loginFamily(provider)
	// Covey's own sign-ins live in STATE/agentchat/signins/<agent>/<name>.
	if same(filepath.Dir(m.signinDir(fam, "x"))) {
		return ""
	}
	if root := filepath.Dir(m.signinDir(fam, "x")); filepath.Dir(dir) == root || func() bool {
		r, err := filepath.EvalSymlinks(root)
		return err == nil && filepath.Dir(dir) == r
	}() {
		return filepath.Base(dir)
	}
	for _, l := range m.logins(m.Settings()) {
		if loginFamily(l.Provider) == fam && same(l.ConfigDir) {
			return l.Name
		}
	}
	return ""
}

// RegisterCLI adds or refreshes a CLI session; the process must be running on this device.
func (m *Manager) RegisterCLI(req CLIRegister) (CLISession, error) {
	if req.PID <= 0 || CLIID(req.PID) == "" {
		return CLISession{}, fmt.Errorf("%w: no running process %d", ErrBadRequest, req.PID)
	}
	id := CLIID(req.PID)
	if req.ID != "" && req.ID != id {
		return CLISession{}, fmt.Errorf("%w: process %d is not %s", ErrBadRequest, req.PID, req.ID)
	}
	p, err := m.provider(req.Provider)
	if err != nil {
		return CLISession{}, err
	}
	now := time.Now().UnixMilli()
	m.cli.mu.Lock()
	defer m.cli.mu.Unlock()
	list := m.cliLocked()
	s, ok := list[id]
	changed := !ok
	if !ok {
		s = &CLISession{ID: id, PID: req.PID, Provider: p.ID, Started: now}
		list[id] = s
	}
	set := func(dst *string, v string) {
		if v = strings.TrimSpace(v); v != "" && *dst != v {
			*dst, changed = v, true
		}
	}
	s.ProviderName = p.Name
	if req.Account == "" && req.ConfigDir != "" && s.Account == "" {
		req.Account = m.cliAccount(p.ID, req.ConfigDir)
	}
	set(&s.Account, req.Account)
	set(&s.Cwd, req.Cwd)
	set(&s.Permissions, req.Permissions)
	set(&s.NativeID, req.NativeID)
	set(&s.Transcript, req.Transcript)
	set(&s.Model, req.Model)
	set(&s.Chat, req.Chat)
	set(&s.Remote, req.Remote)
	set(&s.Title, req.Title)
	s.Seen = now
	if changed {
		m.saveCLILocked()
	}
	return m.cliLabelled(*s), nil
}

// cliLabelled fills what the app shows: the sign-in's label and a title.
func (m *Manager) cliLabelled(s CLISession) CLISession {
	s.AccountLabel = m.accountLabel(Info{Provider: s.Provider, Account: s.Account})
	if s.Title == "" && s.Chat != "" {
		if c, err := m.Get(s.Chat); err == nil {
			s.Title = c.Info().Title
		}
	}
	if s.Title == "" && s.NativeID != "" {
		m.histMu.Lock()
		for _, e := range m.hist[s.Provider].entries {
			if e.NativeID == s.NativeID {
				s.Title = e.Title
			}
		}
		m.histMu.Unlock()
	}
	// No title yet: a new chat (nothing typed). Screens show "New chat"; the folder is
	// shown beside it, never as the topic.
	return s
}

// CLISessions lists the CLI sessions still running, newest first.
func (m *Manager) CLISessions() []CLISession {
	m.cli.mu.Lock()
	list := make([]CLISession, 0, len(m.cli.list))
	for _, s := range m.cliLocked() {
		list = append(list, *s)
	}
	m.cli.mu.Unlock()
	for i := range list {
		list[i] = m.cliLabelled(list[i])
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Started > list[j].Started })
	return list
}

// CLISession returns one running CLI session.
func (m *Manager) CLISession(id string) (CLISession, error) {
	for _, s := range m.CLISessions() {
		if s.ID == id {
			return s, nil
		}
	}
	return CLISession{}, ErrNoSession
}

// cliOpen reports the running CLI session that has chat info open, if any.
func (m *Manager) cliOpen(info Info, list []CLISession) *CLISession {
	for i, s := range list {
		if s.Chat == info.ID || info.NativeID != "" && s.NativeID == info.NativeID && s.Provider == info.Provider {
			return &list[i]
		}
	}
	return nil
}

// CLIStatusOf is the statusline's readout for CLI session id: the interaction mode and the
// sign-in's limits from Covey's last readout (it never waits for the agents).
func (m *Manager) CLIStatusOf(id string) (CLIStatus, error) {
	s, err := m.CLISession(id)
	if err != nil {
		return CLIStatus{}, err
	}
	m.WantQuota()
	out := CLIStatus{Session: s}
	out.Mode, _ = m.DeviceMode()
	if out.Mode == "" {
		out.Mode = ModeUnattended
	}
	fam := loginFamily(s.Provider)
	account := s.Account
	if account == "" {
		// The default sign-in is the same account as one of Covey's when that one is held.
		if same := m.defaultSignin(fam).same; same != "" {
			account = same
		}
	}
	for _, q := range m.AccountQuotas(false) {
		if loginFamily(q.Provider) != fam || q.Account != account {
			continue
		}
		out.Limits, out.LimitsError = q.Limits, q.Error
		return out, nil
	}
	return out, nil
}

func (m *Manager) cliRoutes(mux interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}) {
	mux.HandleFunc("POST "+Prefix+"/cli", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req CLIRegister
		if !decode(w, r, &req) {
			return
		}
		s, err := m.RegisterCLI(req)
		reply(w, s, err)
	})
	mux.HandleFunc("GET "+Prefix+"/cli", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"sessions": m.CLISessions()})
	})
	mux.HandleFunc("POST "+Prefix+"/cli/{id}/ring", func(w http.ResponseWriter, r *http.Request) {
		// A terminal's owner is at this device: ring, notify or buzz it here.
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req struct{ Mode, Message string }
		if !decode(w, r, &req) {
			return
		}
		if _, err := m.CLISession(r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		rq, err := ring.Request{Mode: req.Mode, Message: req.Message}.Normalize()
		if err == nil && m.LocalRing == nil {
			err = errors.New("this device cannot ring itself")
		}
		if err == nil {
			err = m.LocalRing(r.Context(), rq.Mode, rq.Message)
		}
		reply(w, map[string]any{"here": true, "mode": rq.Mode}, err)
	})
	mux.HandleFunc("GET "+Prefix+"/cli/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		st, err := m.CLIStatusOf(r.PathValue("id"))
		if errors.Is(err, ErrNoSession) {
			err = fmt.Errorf("%w: CLI session %s is not running", ErrNoSession, r.PathValue("id"))
		}
		reply(w, st, err)
	})
}
