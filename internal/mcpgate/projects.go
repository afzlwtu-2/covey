// Which MCP servers a project's chats see from the start (~/.afzl-covey/mcp/projects.json on this device), and the one-time change from agents that load every server to servers on demand.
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
	"strings"
	"syscall"
	"time"
)

type projects struct {
	Version  int                 `json:"version"`
	Projects map[string][]string `json:"projects"` // folder → servers
}

// ProjectsFile is where the choices are; its folder is watched for changes.
func ProjectsFile(hub string) string { return filepath.Join(hub, "mcp", "projects.json") }

func loadProjects(hub string) (projects, bool, error) {
	p := projects{Version: 1, Projects: map[string][]string{}}
	b, err := os.ReadFile(ProjectsFile(hub))
	if errors.Is(err, os.ErrNotExist) {
		return p, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if p.Projects == nil {
		p.Projects = map[string][]string{}
	}
	return p, true, err
}

// ProjectServers are the servers of the nearest folder with choices, from dir upwards.
func ProjectServers(hub, dir string) []string {
	p, _, err := loadProjects(hub)
	if err != nil || dir == "" {
		return nil
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if list, ok := p.Projects[d]; ok {
			return list
		}
		if d == filepath.Dir(d) {
			return nil
		}
	}
}

// SetProject turns a server on or off for the project in dir. A subfolder without choices of its
// own starts with those it had from above.
func SetProject(hub, dir, name string, on bool) error {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || !mcpreg.ValidName(name) {
		return errors.New("give the project's absolute folder and a server name")
	}
	return change(hub, func(p *projects) error {
		list := slices.DeleteFunc(slices.Clone(ProjectServers(hub, dir)), func(n string) bool { return n == name })
		if on {
			list = append(list, name)
			slices.Sort(list)
		}
		p.Projects[dir] = list
		if len(list) == 0 && len(ProjectServers(hub, filepath.Dir(dir))) == 0 {
			delete(p.Projects, dir)
		}
		return nil
	})
}

// change edits the file under a lock: several agents may do so at once.
func change(hub string, edit func(*projects) error) error {
	dir := filepath.Dir(ProjectsFile(hub))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".projects.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	p, _, err := loadProjects(hub)
	if err != nil {
		return fmt.Errorf("%s: %w", ProjectsFile(hub), err)
	}
	if err = edit(&p); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteAtomic(ProjectsFile(hub), append(b, '\n'), 0o600)
}

// Connect registers Covey's own MCP server d with every coding agent found on this device and
// returns their names.
func Connect(home string, d mcpreg.Def) ([]string, error) {
	return setCovey(home, func(s *mcpreg.Server, agent string) { s.Agents[agent] = true }, &d)
}

// Disconnect takes Covey's server out of every agent and gives them back the servers OnDemand
// had taken over.
func Disconnect(home string) ([]string, error) {
	hub := Hub(home)
	r, _, err := mcpreg.Load(hub)
	if err != nil {
		return nil, err
	}
	for name, s := range r.Servers {
		for agent := range s.Before {
			s.Agents[agent] = true
		}
		s.Before = nil
		r.Servers[name] = s
	}
	if err = mcpreg.Save(hub, r); err != nil {
		return nil, err
	}
	out, err := setCovey(home, func(s *mcpreg.Server, agent string) { s.Agents[agent] = false }, nil)
	if err == nil {
		// Connecting again moves them again; the projects' choices are kept.
		err = change(hub, func(p *projects) error { p.Version = 0; return nil })
	}
	return out, err
}

func setCovey(home string, set func(s *mcpreg.Server, agent string), d *mcpreg.Def) ([]string, error) {
	o := mcpreg.Options{Home: home, Hub: Hub(home)}
	r, err := mcpreg.Ensure(o)
	if err != nil {
		return nil, err
	}
	s, ok := r.Servers["covey"]
	if !ok && d == nil {
		return []string{}, nil
	}
	if d != nil {
		s.Def, s.Override, s.Removed = *d, nil, false
	}
	if s.Agents == nil {
		s.Agents = map[string]bool{}
	}
	names := []string{}
	for _, t := range mcpreg.Targets(home) {
		set(&s, t.ID)
		names = append(names, t.Label)
	}
	r.Servers["covey"] = s
	if err = mcpreg.Save(o.Hub, r); err != nil {
		return nil, err
	}
	_, err = mcpreg.Apply(o)
	return names, err
}

// OnDemand makes every agent on this device start with Covey's own MCP server only: the other
// servers stay in the registry and are started through Covey when they are used. It runs once
// (again with force). A server only the agent itself can run stays in the agents that have it;
// kept says why.
func OnDemand(ctx context.Context, home string, force bool) (moved []string, kept map[string]string, err error) {
	hub := Hub(home)
	if p, done, err := loadProjects(hub); done && p.Version > 0 || err != nil {
		if err != nil || !force {
			return nil, nil, err
		}
	}
	o := mcpreg.Options{Home: home, Hub: hub}
	r, err := mcpreg.Ensure(o)
	if err != nil {
		return nil, nil, err
	}
	covey, ok := r.Servers["covey"]
	if !ok || covey.Removed || !slices.Contains(mapValues(covey.Agents), true) {
		return nil, nil, nil // without Covey's own server the agents would be left with none
	}
	found, _ := mcpreg.ReadAll(home)
	r, _ = mcpreg.Import(r, found)
	kept = map[string]string{}
	for name, s := range r.Servers {
		if s.Removed || own(name, s.Def) || !slices.Contains(mapValues(s.Agents), true) {
			continue
		}
		why := Usable(s)
		if why == nil && s.URL != "" {
			why = reachable(ctx, s.Def)
		}
		if why != nil {
			kept[name] = why.Error()
			continue
		}
		for agent, on := range s.Agents {
			// An agent without Covey's server keeps what it has.
			if on && covey.Agents[agent] {
				s.Agents[agent] = false
				if s.Before == nil {
					s.Before = map[string]bool{}
				}
				s.Before[agent] = true
			}
		}
		r.Servers[name] = s
		moved = append(moved, name)
	}
	slices.Sort(moved)
	if err = mcpreg.Save(hub, r); err != nil {
		return nil, nil, err
	}
	if _, err = mcpreg.Apply(o); err != nil {
		return nil, nil, err
	}
	return moved, kept, change(hub, func(p *projects) error { p.Version = 1; return nil })
}

// reachable reports whether Covey can use a server at an address without the agent's sign-in.
func reachable(ctx context.Context, d mcpreg.Def) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, _, err := connect(ctx, d, "", func() {})
	if err != nil {
		return err
	}
	c.close()
	return nil
}

func mapValues(m map[string]bool) []bool {
	var out []bool
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// Signature is a tool in one line: "name(needed, optional?): what it does".
func (t Tool) Signature() string {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	_ = json.Unmarshal(t.Schema, &s)
	args := slices.Clone(s.Required)
	var more []string
	for name := range s.Properties {
		if !slices.Contains(args, name) {
			more = append(more, name+"?")
		}
	}
	slices.Sort(more)
	line := t.Name + "(" + strings.Join(append(args, more...), ", ") + ")"
	if about := firstSentence(Listing{Title: t.Title, Instructions: t.Description}); about != "" {
		line += ": " + about
	}
	return line
}
