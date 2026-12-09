// Records each coding-agent pane's status (working, waiting, done) from its hooks, lists the live ones and applies answers to them.
package agentwatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"covey/internal/alerts"
)

// Pane statuses.
const (
	Working = "working"
	Waiting = "waiting"
	Done    = "done"
	Failed  = "failed"
)

// Agent is one coding agent (Claude Code, Codex, …) and what it last reported.
type Agent struct {
	Key     string          `json:"key"`
	Source  string          `json:"source,omitempty"`
	Status  string          `json:"status"`
	Title   string          `json:"title,omitempty"`
	Body    string          `json:"body,omitempty"`
	Host    string          `json:"host,omitempty"`
	Cwd     string          `json:"cwd,omitempty"`
	Session string          `json:"tmux_session,omitempty"`
	Window  string          `json:"tmux_window,omitempty"`
	Pane    string          `json:"tmux_pane,omitempty"`
	Socket  string          `json:"socket,omitempty"`
	AlertID string          `json:"alert_id,omitempty"`
	Prompt  string          `json:"prompt,omitempty"`
	Options []alerts.Option `json:"options,omitempty"`
	Screen  string          `json:"screen,omitempty"`
	At      int64           `json:"at"` // Unix milliseconds of the last change
}

// Answer is what a subscribed device sends into an agent's pane.
type Answer struct {
	Agent   string `json:"agent"`
	AlertID string `json:"alert_id,omitempty"`
	Option  string `json:"option,omitempty"`
	Text    string `json:"text,omitempty"`
	Key     string `json:"key,omitempty"`
}

// ErrUnknownAgent means no live agent pane has that key.
var ErrUnknownAgent = errors.New("that agent is no longer running")

// staleAfter drops an agent that has not reported for this long.
const staleAfter = 24 * time.Hour

// AgentsDir holds one status file per agent pane.
func AgentsDir(state string) string { return filepath.Join(alerts.Dir(state), "agents") }

func hash(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%016x", h.Sum64())[:10]
}

// Key names an agent: its tmux pane on its tmux server, or its program and directory outside tmux.
func Key(socket, pane, source, cwd string) string {
	if pane != "" {
		return "t" + hash(socket) + "-" + strings.TrimPrefix(pane, "%")
	}
	return "c" + hash(source+"\x00"+cwd)
}

func validKey(k string) bool {
	if k == "" || len(k) > 48 {
		return false
	}
	for _, r := range k {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func agentPath(state, key string) string { return filepath.Join(AgentsDir(state), key+".json") }

func readAgent(state, key string) (Agent, bool) {
	var a Agent
	raw, err := os.ReadFile(agentPath(state, key))
	if err != nil || json.Unmarshal(raw, &a) != nil || a.Key != key {
		return Agent{}, false
	}
	return a, true
}

// Record merges a status report into the agent's file. A repeated "working" within a minute
// is not rewritten, so per-tool hooks cost one read.
func Record(state string, a Agent) (Agent, error) {
	if a.Key == "" {
		a.Key = Key(a.Socket, a.Pane, a.Source, a.Cwd)
	}
	if !validKey(a.Key) {
		return a, errors.New("invalid agent key")
	}
	now := time.Now().UnixMilli()
	if old, ok := readAgent(state, a.Key); ok {
		if a.Status == Working && old.Status == Working && now-old.At < time.Minute.Milliseconds() {
			return old, nil
		}
		for _, f := range []struct{ dst, src *string }{
			{&a.Source, &old.Source}, {&a.Host, &old.Host}, {&a.Cwd, &old.Cwd},
			{&a.Session, &old.Session}, {&a.Window, &old.Window}, {&a.Socket, &old.Socket},
		} {
			if *f.dst == "" {
				*f.dst = *f.src
			}
		}
		if a.Title == "" && a.Status == Working {
			a.Title = old.Title
		}
	}
	if a.Status != Waiting {
		a.Prompt, a.Options = "", nil
	}
	a.Screen = ""
	a.At = now
	b, err := json.Marshal(a)
	if err != nil {
		return a, err
	}
	return a, alerts.WritePrivate(agentPath(state, a.Key), b)
}

var statusOrder = map[string]int{Waiting: 0, Failed: 1, Working: 2, Done: 3}

// List returns the live agents, waiting ones first, with each waiting agent's screen and choices
// read now. Agents whose pane closed, or that went quiet for a day, are forgotten.
func List(state string) []Agent {
	entries, err := os.ReadDir(AgentsDir(state))
	if err != nil {
		return []Agent{}
	}
	now := time.Now()
	servers := map[string]map[string]bool{}
	out := []Agent{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		key := strings.TrimSuffix(name, ".json")
		a, ok := readAgent(state, key)
		if !ok || now.Sub(time.UnixMilli(a.At)) > staleAfter {
			_ = os.Remove(filepath.Join(AgentsDir(state), name))
			continue
		}
		if a.Pane != "" {
			live, seen := servers[a.Socket]
			if !seen {
				live, _ = livePanes(a.Socket)
				servers[a.Socket] = live
			}
			if !live[a.Pane] {
				_ = os.Remove(filepath.Join(AgentsDir(state), name))
				continue
			}
			if a.Status == Waiting {
				a.Screen = Capture(a.Socket, a.Pane)
				if prompt, opts := ParseOptions(a.Screen); len(opts) > 0 {
					a.Prompt, a.Options = prompt, opts
				}
			}
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if statusOrder[out[i].Status] != statusOrder[out[j].Status] {
			return statusOrder[out[i].Status] < statusOrder[out[j].Status]
		}
		return out[i].At > out[j].At
	})
	for i := range out {
		out[i].Socket = ""
	}
	return out
}

// WithChoices adds the pane's numbered choices to an alert about a waiting agent.
func WithChoices(state string, al alerts.Alert) alerts.Alert {
	if al.Agent == "" || len(al.Options) > 0 || (al.Kind != alerts.KindApproval && al.Kind != alerts.KindQuestion) {
		return al
	}
	a, ok := readAgent(state, al.Agent)
	if !ok || a.Pane == "" {
		return al
	}
	if prompt, opts := ParseOptions(Capture(a.Socket, a.Pane)); len(opts) > 0 {
		al.Prompt, al.Options = prompt, opts
		a.Prompt, a.Options = prompt, opts
		if b, err := json.Marshal(a); err == nil {
			_ = alerts.WritePrivate(agentPath(state, a.Key), b)
		}
	}
	return al
}

// Apply types an answer into a live agent pane and marks the agent working again.
func Apply(state string, ans Answer) (Agent, error) {
	if !validKey(ans.Agent) {
		return Agent{}, ErrUnknownAgent
	}
	a, ok := readAgent(state, ans.Agent)
	if !ok || a.Pane == "" {
		return Agent{}, ErrUnknownAgent
	}
	if live, err := livePanes(a.Socket); err != nil || !live[a.Pane] {
		return Agent{}, ErrUnknownAgent
	}
	if err := sendKeys(a.Socket, a.Pane, ans); err != nil {
		return a, err
	}
	if ans.Key != "" && !strings.EqualFold(ans.Key, "enter") && !strings.EqualFold(ans.Key, "escape") {
		// Moving a cursor does not answer anything yet.
		return a, nil
	}
	a.Status, a.AlertID = Working, ""
	updated, err := Record(state, a)
	updated.Socket = ""
	return updated, err
}
