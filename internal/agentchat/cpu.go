// A chat's share of the CPU: normal, or only what nothing else needs. Applied when its agent starts, when the owner changes it, and by the periodic process scan to what the chat started since.
package agentchat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"covey/internal/chatprocs"
	"covey/internal/cpushare"
)

// applyShare is replaced in tests.
var applyShare = cpushare.Apply

// setCPU changes the chat's choice and applies it to everything it runs now.
func (m *Manager) setCPU(s *Session, v string) error {
	if !cpushare.Valid(v) {
		return fmt.Errorf("%w: cpu is %s or %s", ErrBadRequest, cpushare.Default, cpushare.Least)
	}
	if !cpushare.Supported() {
		return fmt.Errorf("%w: this device cannot limit a chat's CPU", ErrBadRequest)
	}
	was := s.Info().CPU
	if was == v {
		return nil
	}
	s.cpuMu.Lock()
	err := applyShare(s.Info().ID, chatPIDs(s, chatprocs.Scan()), v == cpushare.Least)
	if err == nil {
		s.update(func(i *Info) { i.CPU = v })
	}
	s.cpuMu.Unlock()
	if err != nil {
		return fmt.Errorf("the CPU setting could not be changed: %w", err)
	}
	s.noteAgentProcess(v)
	return nil
}

// applyCPU puts what the chat started since on spare CPU when that is its choice. A chat on
// the normal share needs nothing: its processes start there.
func (m *Manager) applyCPU(s *Session, scan func() map[string][]chatprocs.Proc) {
	if s.Info().CPU != cpushare.Least {
		return
	}
	all := scan()
	s.cpuMu.Lock()
	defer s.cpuMu.Unlock()
	if s.Info().CPU != cpushare.Least { // changed meanwhile
		return
	}
	s.noteAgentProcess(cpushare.Least)
	_ = applyShare(s.Info().ID, chatPIDs(s, all), true) // tried again at the next scan
}

func chatPIDs(s *Session, all map[string][]chatprocs.Proc) []int {
	var pids []int
	for _, p := range all[s.Info().ID] {
		if p.State != 'Z' {
			pids = append(pids, p.PID)
		}
	}
	return pids
}

// agentProcess is the agent of a chat on spare CPU. It runs outside Covey's own service then,
// so systemd does not end it when Covey dies without stopping its agents.
type agentProcess struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
}

func (s *Session) agentProcessFile() string { return filepath.Join(s.dir, "agent-process.json") }

func (s *Session) noteAgentProcess(cpu string) {
	pid, _ := s.root()
	if cpu != cpushare.Least || pid == 0 || s.dir == "" {
		s.cpuNoted.Store(0)
		_ = os.Remove(s.agentProcessFile())
		return
	}
	if s.cpuNoted.Swap(int64(pid)) == int64(pid) {
		return
	}
	if b, err := json.Marshal(agentProcess{pid, chatprocs.StartTime(pid)}); err == nil {
		_ = writeAtomic(s.agentProcessFile(), b)
	}
}

// endLeftAgents stops agents that outlived a Covey that crashed: their chat would otherwise get
// a second agent. Jobs the chat detached go on.
func (m *Manager) endLeftAgents() {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		b, err := os.ReadFile(s.agentProcessFile())
		if err != nil {
			continue
		}
		_ = os.Remove(s.agentProcessFile())
		var a agentProcess
		if json.Unmarshal(b, &a) == nil && a.PID > 1 && a.Start != 0 {
			_, _ = chatprocs.Stop(s.Info().ID, a.PID, a.Start, 0, "", 3*time.Second)
		}
	}
}
