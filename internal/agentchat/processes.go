// The processes each chat started (shells, browsers, servers, zombies): a count in the chat's info kept current by a periodic /proc scan, and the API that lists them with their CPU and memory use and stops one.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"time"

	"covey/internal/chatprocs"
)

// procRoot is the agent process Covey started for a chat and the last argument of its
// command line, which the agent's wrappers (ch run, sh -c exec) pass on to the agent CLI.
type procRoot struct {
	pid    int
	marker string
}

func (s *Session) setProcRoot(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	r := &procRoot{pid: cmd.Process.Pid}
	if n := len(cmd.Args); n > 1 {
		r.marker = cmd.Args[n-1]
	}
	s.procRoot.Store(r)
}

func (s *Session) root() (int, string) {
	if r := s.procRoot.Load(); r != nil {
		return r.pid, r.marker
	}
	return 0, ""
}

// ErrProcessRefused: the process is not one of the chat's jobs, is part of the agent, or has
// already ended.
var ErrProcessRefused = errors.New("process refused")

// processScanEvery is how often the chats' process counts are refreshed (Android less often:
// each scan wakes the CPU).
func processScanEvery() time.Duration {
	if runtime.GOOS == "android" {
		return 30 * time.Second
	}
	return 10 * time.Second
}

// runProcessCounts keeps every chat's Processes count current until ctx ends.
func (m *Manager) runProcessCounts(ctx context.Context) {
	if !chatprocs.Supported() {
		return
	}
	t := time.NewTicker(processScanEvery())
	defer t.Stop()
	for {
		m.refreshProcessCounts(chatprocs.Scan())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refreshProcessCounts updates each chat's count from a scan; the info changes (and clients
// hear of it) only when a count changes.
func (m *Manager) refreshProcessCounts(all map[string][]chatprocs.Proc) {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		m.applyCPU(s, func() map[string][]chatprocs.Proc { return all })
		root, marker := s.root()
		n := chatprocs.Group(all[s.Info().ID], root, marker, nil).Count()
		if s.Info().Processes != n {
			s.updateQuiet(func(i *Info) { i.Processes = n })
		}
	}
}

// Processes lists what chat id runs, with each job's CPU (over the last half second or since
// the previous read) and memory use.
func (m *Manager) Processes(id string) (chatprocs.Usage, error) {
	s, err := m.Get(id)
	if err != nil {
		return chatprocs.Usage{}, err
	}
	if !chatprocs.Supported() {
		return chatprocs.Usage{Jobs: []chatprocs.Job{}, At: time.Now().UnixMilli()}, nil
	}
	now := time.Now()
	if m.procSampler.Age(now) > 5*time.Second {
		m.procSampler.CPU(chatprocs.Scan(), now)
		time.Sleep(500 * time.Millisecond)
		now = time.Now()
	}
	all := chatprocs.Scan()
	cpu := m.procSampler.CPU(all, now)
	root, marker := s.root()
	u := chatprocs.Group(all[id], root, marker, cpu)
	u.At = now.UnixMilli()
	if s.Info().Processes != u.Count() {
		n := u.Count()
		s.updateQuiet(func(i *Info) { i.Processes = n })
	}
	return u, nil
}

// StopProcess ends one of chat id's jobs (the process and everything it started) and returns
// the list afterwards. The agent and its MCP servers are refused: stopping the chat ends them.
func (m *Manager) StopProcess(id string, pid int, start uint64) (chatprocs.Usage, error) {
	s, err := m.Get(id)
	if err != nil {
		return chatprocs.Usage{}, err
	}
	root, marker := s.root()
	if _, err := chatprocs.Stop(id, pid, start, root, marker, 3*time.Second); err != nil {
		return chatprocs.Usage{}, fmt.Errorf("%w: %s", ErrProcessRefused, err)
	}
	return m.Processes(id)
}
