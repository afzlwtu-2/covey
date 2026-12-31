// Package mcpgate lets agents use the MCP servers in Covey's registry without loading them: a server starts at its first call, its list of tools is remembered on disk, and each project has the servers whose tools its chats see from the start.
package mcpgate

import (
	"context"
	"covey/internal/fileutil"
	"covey/internal/mcpreg"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cespare/xxhash/v2"
)

// Connectors stands, in a project's choices, for the connectors of the owner's claude.ai account,
// which only Claude Code itself can load.
const Connectors = "claude.ai"

// Tool is one tool as its server describes it.
type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"inputSchema,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// Listing is what a server said about itself when it last ran.
type Listing struct {
	Hash         string `json:"hash"` // of its definition: a changed one is asked again
	Title        string `json:"title,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Tools        []Tool `json:"tools"`
	At           int64  `json:"at"` // Unix seconds
}

// Server is one the agent can use.
type Server struct {
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
	On    bool   `json:"on"` // its tools show from the start in this project
	// Loaded: this agent starts it itself, so Covey does not offer it again.
	Loaded  bool `json:"loaded,omitempty"`
	Tools   int  `json:"tools,omitempty"` // 0: not known before its first start
	Running bool `json:"running,omitempty"`
}

// Gate serves one agent session.
type Gate struct {
	Home, State string
	Agent       string // claude, codex, qwen, agy…
	Dir         string // where servers run
	Project     string // whose choices count
	// Changed is called when a running server's tools changed.
	Changed func()

	mu      sync.Mutex
	running map[string]*session
}

type session struct {
	mu   sync.Mutex // held while it starts
	conn conn
	hash string
}

func (g *Gate) hub() string { return Hub(g.Home) }

// Hub is the folder of the owner's Agent Hub.
func Hub(home string) string { return filepath.Join(home, ".afzl-covey") }

// own reports Covey's own entries, which are not offered through Covey.
func own(name string, d mcpreg.Def) bool {
	return name == "covey" || filepath.Base(d.Command) == "covey" && d.SecretEnv == ""
}

// Servers lists what the registry has for this agent.
func (g *Gate) Servers() ([]Server, error) {
	r, _, err := mcpreg.Load(g.hub())
	if err != nil {
		return nil, err
	}
	on := ProjectServers(g.hub(), g.Project)
	var out []Server
	for name, s := range r.Servers {
		if s.Removed || own(name, s.Def) {
			continue
		}
		v := Server{Name: name, About: s.About, On: slices.Contains(on, name), Loaded: s.Agents[g.Agent]}
		if l, ok := g.cached(name, definition(s, g.Agent)); ok {
			v.Tools = len(l.Tools)
			if v.About == "" {
				v.About = firstSentence(l)
			}
		}
		g.mu.Lock()
		if x := g.running[name]; x != nil && x.mu.TryLock() {
			v.Running = x.conn != nil && x.conn.alive()
			x.mu.Unlock()
		}
		g.mu.Unlock()
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func firstSentence(l Listing) string {
	for _, text := range []string{l.Instructions, l.Title} {
		text = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(text), "# "))
		text, _, _ = strings.Cut(text, "\n")
		if i := strings.Index(text, ". "); i > 0 {
			text = text[:i]
		}
		if text != "" {
			r := []rune(text)
			if len(r) > 120 {
				text = string(r[:119]) + "…"
			}
			return text
		}
	}
	return ""
}

// definition is how agent runs s. An agent's own version counts only when it holds no key that
// sits in that agent's config.
func definition(s mcpreg.Server, agent string) mcpreg.Def {
	if d := s.For(agent); !mcpreg.HasKept(d) {
		return d
	}
	return s.Def
}

// Usable reports why Covey cannot run a server for agents (nil when it can).
func Usable(s mcpreg.Server) error {
	d := s.Def
	switch {
	case mcpreg.HasKept(d):
		return errors.New("its key is only in the agent's own config; put it in the credential store and name the entry in the hub")
	case d.Type == "sse":
		return errors.New("it uses the old SSE connection, which only the agent itself supports")
	}
	return nil
}

func (g *Gate) lookup(name string) (mcpreg.Def, error) {
	r, _, err := mcpreg.Load(g.hub())
	if err != nil {
		return mcpreg.Def{}, err
	}
	s, ok := r.Servers[name]
	if !ok || s.Removed || own(name, s.Def) {
		return mcpreg.Def{}, fmt.Errorf("there is no MCP server %q (action=list)", name)
	}
	if err := Usable(s); err != nil {
		return mcpreg.Def{}, fmt.Errorf("%s: %w", name, err)
	}
	return definition(s, g.Agent), nil
}

// start returns the running server, starting it when needed.
func (g *Gate) start(ctx context.Context, name string) (conn, error) {
	d, err := g.lookup(name)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.running == nil {
		g.running = map[string]*session{}
	}
	s := g.running[name]
	if s == nil {
		s = &session{}
		g.running[name] = s
	}
	g.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := hashOf(d)
	if s.conn != nil && s.conn.alive() && s.hash == hash {
		return s.conn, nil
	}
	if s.conn != nil {
		s.conn.close()
		s.conn = nil
	}
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	c, l, err := connect(ctx, d, g.Dir, func() { g.refresh(name) })
	if err != nil {
		return nil, fmt.Errorf("%s did not start: %w", name, err)
	}
	s.conn, s.hash = c, hash
	l.Hash = hash
	g.remember(name, l)
	return c, nil
}

func connect(ctx context.Context, d mcpreg.Def, dir string, changed func()) (conn, Listing, error) {
	var l Listing
	var c conn
	if d.URL != "" {
		c = openAddress(d)
	} else {
		var err error
		if c, err = startProgram(d, dir, changed); err != nil {
			return nil, l, err
		}
	}
	raw, err := c.call(ctx, "initialize", map[string]any{"protocolVersion": protocolVersion,
		"capabilities": map[string]any{"roots": map[string]any{}}, "clientInfo": map[string]string{"name": "covey", "version": "1"}})
	if err == nil {
		var hello struct {
			Instructions string                       `json:"instructions"`
			ServerInfo   struct{ Name, Title string } `json:"serverInfo"`
		}
		_ = json.Unmarshal(raw, &hello)
		l.Title, l.Instructions = hello.ServerInfo.Title, hello.Instructions
		if l.Title == "" {
			l.Title = hello.ServerInfo.Name
		}
		c.notify("notifications/initialized", map[string]any{})
		l.Tools, err = listTools(ctx, c)
	}
	if err != nil {
		c.close()
		return nil, l, err
	}
	l.At = time.Now().Unix()
	return c, l, nil
}

func listTools(ctx context.Context, c conn) ([]Tool, error) {
	out, cursor := []Tool{}, ""
	for range 50 {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools []Tool `json:"tools"`
			Next  string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Tools...)
		if cursor = page.Next; cursor == "" {
			break
		}
	}
	return out, nil
}

// refresh asks a running server for its tools again.
func (g *Gate) refresh(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), startWait)
	defer cancel()
	c, err := g.start(ctx, name)
	if err != nil {
		return
	}
	tools, err := listTools(ctx, c)
	if err != nil {
		return
	}
	d, err := g.lookup(name)
	if err != nil {
		return
	}
	if l, ok := g.cached(name, d); ok {
		l.Tools, l.At = tools, time.Now().Unix()
		g.remember(name, l)
	}
	if g.Changed != nil {
		g.Changed()
	}
}

// Tools is what a server offers, from its last run or by starting it now.
func (g *Gate) Tools(ctx context.Context, name string) (Listing, error) {
	d, err := g.lookup(name)
	if err != nil {
		return Listing{}, err
	}
	if l, ok := g.cached(name, d); ok {
		return l, nil
	}
	if _, err = g.start(ctx, name); err != nil {
		return Listing{}, err
	}
	l, _ := g.cached(name, d)
	return l, nil
}

// Known is Tools without starting anything.
func (g *Gate) Known(name string) (Listing, bool) {
	d, err := g.lookup(name)
	if err != nil {
		return Listing{}, false
	}
	return g.cached(name, d)
}

// Call runs a tool and returns the server's result as it came.
func (g *Gate) Call(ctx context.Context, name, tool string, args map[string]any) (json.RawMessage, error) {
	c, err := g.start(ctx, name)
	if err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return c.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": args})
}

// Stop ends one server; Close ends all of them.
func (g *Gate) Stop(name string) {
	g.mu.Lock()
	s := g.running[name]
	delete(g.running, name)
	g.mu.Unlock()
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.conn != nil {
			s.conn.close()
			s.conn = nil
		}
	}
}

func (g *Gate) Close() {
	g.mu.Lock()
	names := make([]string, 0, len(g.running))
	for n := range g.running {
		names = append(names, n)
	}
	g.mu.Unlock()
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Go(func() { g.Stop(n) })
	}
	wg.Wait()
}

// --- what servers said, on disk ---

// keepLists is how long a list stays that no start renewed.
const keepLists = 60 * 24 * time.Hour

func hashOf(d mcpreg.Def) string {
	b, _ := json.Marshal(d)
	return fmt.Sprintf("%016x", xxhash.Sum64(b))
}

// file is one definition's list: agents may start the same server in different ways.
func (g *Gate) file(name, hash string) string {
	return filepath.Join(g.State, "mcp", "tools", name+"."+hash+".json")
}

func (g *Gate) cached(name string, d mcpreg.Def) (Listing, bool) {
	var l Listing
	if !mcpreg.ValidName(name) {
		return l, false
	}
	hash := hashOf(d)
	b, err := os.ReadFile(g.file(name, hash))
	if err != nil || json.Unmarshal(b, &l) != nil || l.Hash != hash {
		return Listing{}, false
	}
	return l, true
}

func (g *Gate) remember(name string, l Listing) {
	if !mcpreg.ValidName(name) {
		return
	}
	file := g.file(name, l.Hash)
	b, err := json.Marshal(l)
	if err != nil || os.MkdirAll(filepath.Dir(file), 0o700) != nil || fileutil.WriteAtomic(file, b, 0o600) != nil {
		return
	}
	// Lists of definitions that are gone.
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(file), name+".*.json"))
	for _, f := range old {
		if st, err := os.Stat(f); err == nil && f != file && time.Since(st.ModTime()) > keepLists {
			_ = os.Remove(f)
		}
	}
}
