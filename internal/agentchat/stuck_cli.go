// The repeated-failure check for agent CLIs running in a terminal, outside Covey's chats: their hook (`covey stuck hook`) reports each finished tool call here, and once the same failure comes back Settings.StuckAfter times the reply tells the agent to stop retrying it.
package agentchat

import (
	"fmt"
	"sync"
	"time"
)

// CLIToolCall is one finished tool call of an agent CLI in a terminal (POST /v1/chat/stuck/observe).
type CLIToolCall struct {
	Agent   string `json:"agent"`   // claude, qwen…
	Session string `json:"session"` // the CLI's own session ID
	Cwd     string `json:"cwd,omitempty"`
	Model   string `json:"model,omitempty"`
	Tool    string `json:"tool"`              // the tool's name (Bash, Edit, an MCP tool…)
	Command string `json:"command,omitempty"` // a shell tool's command line
	Failed  bool   `json:"failed"`
	Output  string `json:"output,omitempty"` // the error (or output) the agent saw
	Started int64  `json:"started,omitempty"`
}

// CLIStuckReply says whether the CLI session keeps repeating a failure and, if so, what to tell
// its agent.
type CLIStuckReply struct {
	Stuck *Stuck `json:"stuck,omitempty"`
	Note  string `json:"note,omitempty"`
}

// cliTrack is one terminal session's failures.
type cliTrack struct {
	fails failTrack
	stuck *Stuck
	seen  time.Time
}

const (
	cliTrackMax  = 200            // sessions remembered at once
	cliTrackIdle = 12 * time.Hour // a session not heard from this long is forgotten
)

type cliTracks struct {
	mu sync.Mutex
	m  map[string]*cliTrack
}

// shellTools are tool names whose input is a shell command line.
var shellTools = map[string]bool{"Bash": true, "run_shell_command": true, "shell": true, "exec_command": true}

// ObserveCLI counts a terminal agent's finished tool call and reports when it is stuck.
func (m *Manager) ObserveCLI(c CLIToolCall) CLIStuckReply {
	if c.Session == "" || c.Tool == "" {
		return CLIStuckReply{}
	}
	if c.Model == "" {
		// The status line registered the session with its model.
		for _, cs := range m.CLISessions() {
			if cs.NativeID == c.Session && cs.Model != "" {
				c.Model = cs.Model
				break
			}
		}
	}
	if len(c.Output) > 8192 {
		c.Output = c.Output[len(c.Output)-8192:]
	}
	t := &Tool{Name: c.Tool, Status: "done", Output: c.Output}
	if c.Failed {
		t.Status = "failed"
	}
	if shellTools[c.Tool] {
		t.Kind, t.Input = "exec", c.Command
	}
	now := m.stuckNow()
	tr := &m.cliFails
	tr.mu.Lock()
	if tr.m == nil {
		tr.m = map[string]*cliTrack{}
	}
	key := c.Agent + "/" + c.Session
	ct := tr.m[key]
	if ct == nil {
		tr.pruneLocked()
		ct = &cliTrack{}
		tr.m[key] = ct
	}
	ct.seen = time.Now()
	sig, tool := "", ""
	if ct.stuck != nil {
		sig, tool = ct.stuck.Signature, ct.stuck.Tool
	}
	n := ct.fails.observe(t, c.Started, now, sig, tool)
	if n.cleared {
		ct.stuck = nil
	}
	k := m.Settings().StuckAfterN()
	if !n.failed || n.count < 2 || k <= 0 || n.count < k {
		tr.mu.Unlock()
		m.countToolCall(c.info(), n.failed)
		return CLIStuckReply{}
	}
	e := ct.fails.sigs[n.sig]
	first := e != nil && !e.flagged
	if e != nil {
		e.flagged = true
	}
	st := &Stuck{Signature: sigHex(n.sig), Tool: n.key, Error: clipN(n.line, 240), Count: n.count, Since: n.first,
		At: nowMS(), Model: firstNonEmpty(c.Model, "default")}
	if !first && ct.stuck != nil && ct.stuck.Signature == st.Signature {
		st.At = ct.stuck.At
	}
	ct.stuck = st
	tr.mu.Unlock()
	info := c.info()
	m.countToolCall(info, true)
	if first {
		m.recordStuck(info, st)
	}
	// Every further attempt is told again: an agent left alone keeps retrying.
	return CLIStuckReply{Stuck: st, Note: stuckText(st)}
}

func (c CLIToolCall) info() Info {
	title := "Terminal"
	if c.Cwd != "" {
		title = "Terminal · " + c.Cwd
	}
	return Info{ID: "cli-" + c.Session, Title: title, Provider: c.Agent, Model: firstNonEmpty(c.Model, "default")}
}

// pruneLocked forgets idle sessions and, past cliTrackMax, the oldest. tr.mu must be held.
func (tr *cliTracks) pruneLocked() {
	var oldest string
	var at time.Time
	for k, t := range tr.m {
		if time.Since(t.seen) > cliTrackIdle {
			delete(tr.m, k)
			continue
		}
		if oldest == "" || t.seen.Before(at) {
			oldest, at = k, t.seen
		}
	}
	if len(tr.m) >= cliTrackMax && oldest != "" {
		delete(tr.m, oldest)
	}
}

// stuckText is what Covey tells an agent that repeats a failure.
func stuckText(st *Stuck) string {
	return fmt.Sprintf("Covey: the same failure has come back %d times (%s: %s). Retrying the same way will not fix it. "+
		"Find the root cause or try a different approach; if you cannot, stop and tell the owner what blocks you.",
		st.Count, st.Tool, st.Error)
}

// CLIStuck is the failure a terminal session keeps repeating now, or nil.
func (m *Manager) CLIStuck(agent, session string) *Stuck {
	tr := &m.cliFails
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if ct := tr.m[agent+"/"+session]; ct != nil && ct.stuck != nil {
		st := *ct.stuck
		return &st
	}
	return nil
}
