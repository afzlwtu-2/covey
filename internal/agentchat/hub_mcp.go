// The Agent Hub's MCP registry API: the servers every agent shares, with a switch per agent config, and the plan and apply that write them into Claude, Codex, Qwen, Gemini and Antigravity configs.
package agentchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"covey/internal/mcpgate"
	"covey/internal/mcpreg"
)

// mcpRegMu serialises registry edits and applies on this device.
var mcpRegMu sync.Mutex

func (m *Manager) mcpOptions() mcpreg.Options {
	home := m.hubPlaces().home
	return mcpreg.Options{Home: home, Hub: filepath.Join(home, ".afzl-covey")}
}

// HubMCPState is the registry screen: servers (credentials masked), the agent configs it
// writes and what an apply would change.
type HubMCPState struct {
	Registry mcpreg.Registry `json:"registry"`
	Plan     mcpreg.Plan     `json:"plan"`
	Path     string          `json:"path"`
	// Editable: this caller may change the registry (this device, or a paired one with manage).
	Editable bool `json:"editable"`
}

// namesOnly keeps a server's name, kind and agents: a device with the names grant sees no
// command, arguments or address.
func namesOnly(r mcpreg.Registry) mcpreg.Registry {
	out := mcpreg.Registry{Version: r.Version, Servers: map[string]mcpreg.Server{}}
	for name, s := range r.Servers {
		kind := "stdio"
		if s.URL != "" {
			kind = "http"
		}
		out.Servers[name] = mcpreg.Server{Def: mcpreg.Def{Type: kind}, Agents: s.Agents, About: s.About, Removed: s.Removed}
	}
	return out
}

func (m *Manager) hubMCPState(level string) (HubMCPState, error) {
	o := m.mcpOptions()
	plan, err := mcpreg.MakePlan(o)
	if err != nil {
		return HubMCPState{}, err
	}
	r, _, err := mcpreg.Load(o.Hub)
	if err != nil {
		return HubMCPState{}, err
	}
	st := HubMCPState{Registry: mcpreg.Masked(r), Plan: plan, Path: mcpreg.Path(o.Hub), Editable: level == "manage"}
	if level == "names" {
		st.Registry = namesOnly(r)
		st.Plan = mcpreg.Plan{Targets: plan.Targets, Changes: []mcpreg.Change{}, Unmanaged: []mcpreg.Found{}}
		for _, c := range plan.Changes {
			st.Plan.Changes = append(st.Plan.Changes, mcpreg.Change{Target: c.Target, Label: c.Label, Server: c.Server, Op: c.Op, Note: c.Note})
		}
	}
	return st, nil
}

// editMCP loads the registry, lets fn change it and saves it.
func (m *Manager) editMCP(fn func(*mcpreg.Registry) error) error {
	mcpRegMu.Lock()
	defer mcpRegMu.Unlock()
	o := m.mcpOptions()
	r, err := mcpreg.Ensure(o)
	if err != nil {
		return err
	}
	if err := fn(&r); err != nil {
		return err
	}
	if err := mcpreg.Save(o.Hub, r); err != nil {
		return err
	}
	m.kickServerSync()
	return nil
}

// MCPServerEdit is a server added or changed from the Hub screen.
type MCPServerEdit struct {
	Name   string          `json:"name"`
	Def    mcpreg.Def      `json:"def"`
	Agents map[string]bool `json:"agents"`
	About  *string         `json:"about,omitempty"`
	// Shared: drop the agents' own definitions so every agent gets Def.
	Shared bool `json:"shared,omitempty"`
}

func checkDef(d mcpreg.Def) error {
	switch {
	case d.Command == "" && d.URL == "":
		return fmt.Errorf("%w: a server needs a command or a URL", ErrBadRequest)
	case d.Command != "" && d.URL != "":
		return fmt.Errorf("%w: a server has a command or a URL, not both", ErrBadRequest)
	case d.Type != "" && d.Type != "stdio" && d.Type != "http" && d.Type != "sse":
		return fmt.Errorf("%w: type is stdio, http or sse", ErrBadRequest)
	case d.URL != "" && !strings.HasPrefix(d.URL, "https://") && !strings.HasPrefix(d.URL, "http://"):
		return fmt.Errorf("%w: the URL starts with https:// or http://", ErrBadRequest)
	case d.SecretEnv != "" && d.Command == "":
		return fmt.Errorf("%w: credentials from the store need a command", ErrBadRequest)
	}
	return nil
}

func (m *Manager) putMCPServer(e MCPServerEdit) error {
	if !mcpreg.ValidName(e.Name) {
		return fmt.Errorf("%w: a server name is letters, digits, '-', '_' or '.'", ErrBadRequest)
	}
	if err := checkDef(e.Def); err != nil {
		return err
	}
	return m.editMCP(func(r *mcpreg.Registry) error {
		old, had := r.Servers[e.Name]
		s := mcpreg.Server{Def: mcpreg.Unmask(e.Def, old.Def), Agents: map[string]bool{}}
		if had {
			s.Override, s.Agents, s.About, s.Before = old.Override, old.Agents, old.About, old.Before
		}
		if e.About != nil {
			s.About = strings.Join(strings.Fields(*e.About), " ")
		}
		if e.Shared {
			s.Override = nil
		}
		for k, v := range e.Agents {
			s.Agents[k] = v
		}
		r.Servers[e.Name] = s
		return nil
	})
}

var errNoServer = errors.New("no such MCP server in the registry")

func (m *Manager) hubMCPRoutes(mux *http.ServeMux) {
	m.projectMCPRoutes(mux)
	// A paired device needs Agent Hub (manage) for every change (the server checks it).
	mux.HandleFunc("GET "+Prefix+"/hub/mcp", func(w http.ResponseWriter, r *http.Request) {
		// Commands, arguments and URLs can carry credentials too: a paired device sees them
		// only with manage (with which it could change them anyway).
		level := "manage"
		if r.Header.Get(PeerHeader) != "" && r.Header.Get(HubAccessHeader) != "manage" {
			level = "names"
		}
		st, err := m.hubMCPState(level)
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/mcp/servers", func(w http.ResponseWriter, r *http.Request) {
		var req MCPServerEdit
		if !decode(w, r, &req) {
			return
		}
		m.replyMCP(w, m.putMCPServer(req))
	})
	mux.HandleFunc("DELETE "+Prefix+"/hub/mcp/servers", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		m.replyMCP(w, m.editMCP(func(reg *mcpreg.Registry) error {
			s, ok := reg.Servers[name]
			if !ok {
				return errNoServer
			}
			s.Removed = true
			reg.Servers[name] = s
			return nil
		}))
	})
	// Switch one server on or off for one agent config.
	mux.HandleFunc("POST "+Prefix+"/hub/mcp/agent", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name   string `json:"name"`
			Target string `json:"target"`
			On     bool   `json:"on"`
		}
		if !decode(w, r, &req) {
			return
		}
		m.replyMCP(w, m.editMCP(func(reg *mcpreg.Registry) error {
			s, ok := reg.Servers[req.Name]
			if !ok {
				return errNoServer
			}
			if s.Agents == nil {
				s.Agents = map[string]bool{}
			}
			s.Agents[req.Target] = req.On
			if req.On {
				s.Removed = false
			}
			reg.Servers[req.Name] = s
			return nil
		}))
	})
	// Covey's own MCP server (`covey mcp`) for every agent config on this device; the owner
	// reviews and applies it like any other change.
	mux.HandleFunc("POST "+Prefix+"/hub/mcp/covey", func(w http.ResponseWriter, r *http.Request) {
		cmd := lookPathIn(envValue(m.Launcher.environ(), "PATH"), "covey")
		if cmd == "" {
			fail(w, fmt.Errorf("%w: no `covey` command on this device's PATH yet (open a Covey terminal once)", ErrBadRequest))
			return
		}
		m.replyMCP(w, m.editMCP(func(reg *mcpreg.Registry) error {
			agents := map[string]bool{}
			for _, t := range mcpreg.Targets(m.mcpOptions().Home) {
				agents[t.ID] = true
			}
			reg.Servers["covey"] = mcpreg.Server{Def: mcpreg.Def{Command: cmd, Args: []string{"mcp"}}, Agents: agents}
			return nil
		}))
	})
	// Take in the servers agents have that the registry does not.
	mux.HandleFunc("POST "+Prefix+"/hub/mcp/import", func(w http.ResponseWriter, r *http.Request) {
		var added []string
		err := m.editMCP(func(reg *mcpreg.Registry) error {
			found, _ := mcpreg.ReadAll(m.mcpOptions().Home)
			*reg, added = mcpreg.Import(*reg, found)
			return nil
		})
		if err != nil {
			fail(w, mcpErr(err))
			return
		}
		st, err := m.hubMCPState("manage")
		sort.Strings(added)
		reply(w, map[string]any{"state": st, "added": added}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/mcp/apply", func(w http.ResponseWriter, r *http.Request) {
		mcpRegMu.Lock()
		res, err := mcpreg.Apply(m.mcpOptions())
		mcpRegMu.Unlock()
		reply(w, res, err)
	})
}

// ServersOnDemand makes this device's agents start with Covey's own MCP server only, once
// (mcpgate.OnDemand).
func (m *Manager) ServersOnDemand(ctx context.Context) error {
	mcpRegMu.Lock()
	defer mcpRegMu.Unlock()
	moved, _, err := mcpgate.OnDemand(ctx, m.mcpOptions().Home, false)
	if len(moved) > 0 {
		m.kickServerSync()
	}
	return err
}

// ProjectMCP is what a project's chats can use through Covey's MCP server.
type ProjectMCP struct {
	Folder  string           `json:"folder"`
	Servers []mcpgate.Server `json:"servers"`
	// Connectors: the claude.ai account's own connectors load in this project's Claude chats.
	Connectors bool `json:"connectors"`
}

func (m *Manager) projectMCP(s *Session) (ProjectMCP, error) {
	info, home := s.Info(), m.mcpOptions().Home
	p := ProjectMCP{Folder: ProjectFolder(projectRootOf(info.Cwd, home))}
	g := &mcpgate.Gate{Home: home, State: m.State, Agent: info.Provider, Project: p.Folder}
	var err error
	p.Servers, err = g.Servers()
	p.Connectors = slices.Contains(mcpgate.ProjectServers(mcpgate.Hub(home), p.Folder), mcpgate.Connectors)
	return p, err
}

func projectRootOf(dir, home string) string {
	root, _ := ProjectRoot(dir, home)
	return root
}

func (m *Manager) projectMCPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/mcp/project", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		p, err := m.projectMCP(s)
		reply(w, p, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/mcp/project", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name string `json:"name"`
			On   bool   `json:"on"`
		}
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		if !decode(w, r, &req) {
			return
		}
		p, err := m.projectMCP(s)
		if err == nil && req.Name != mcpgate.Connectors && !slices.ContainsFunc(p.Servers, func(v mcpgate.Server) bool { return v.Name == req.Name }) {
			err = fmt.Errorf("%w: there is no MCP server %q", ErrBadRequest, req.Name)
		}
		if err == nil {
			err = mcpgate.SetProject(m.mcpOptions().Hub, p.Folder, req.Name, req.On)
		}
		if err == nil {
			p, err = m.projectMCP(s)
		}
		if info := s.Info(); err == nil && req.Name == mcpgate.Connectors && info.Status != StatusWorking && info.Status != StatusWaiting && info.Background == 0 && s.driver() != nil {
			s.stopDriver() // Claude reads this when it starts, which the next message does
		}
		reply(w, p, err)
	})
}

func mcpErr(err error) error {
	if errors.Is(err, errNoServer) {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return err
}

func (m *Manager) replyMCP(w http.ResponseWriter, err error) {
	if err != nil {
		fail(w, mcpErr(err))
		return
	}
	st, err := m.hubMCPState("manage")
	reply(w, st, err)
}

// lookPathIn finds an executable named name in a PATH value.
func lookPathIn(path, name string) string {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}
