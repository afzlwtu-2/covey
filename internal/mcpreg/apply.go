// Plan and apply the registry: what each agent config gains, loses or changes, then the edit itself, with a backup in the hub's .rollback folder and a re-read so a config the agent rewrote meanwhile is never overwritten.
package mcpreg

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Change is one server added to, removed from or changed in one agent config.
type Change struct {
	Target string `json:"target"`
	Label  string `json:"label"`
	Server string `json:"server"`
	Op     string `json:"op"` // add, remove, change or skip (the agent cannot run it)
	Before *Def   `json:"before,omitempty"`
	After  *Def   `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Found is a server an agent config has that the registry does not manage.
type Found struct {
	Target string `json:"target"`
	Server string `json:"server"`
}

// Plan is what Apply would do.
type Plan struct {
	Targets   []Target          `json:"targets"`
	Changes   []Change          `json:"changes"`
	Unmanaged []Found           `json:"unmanaged"`
	Errors    map[string]string `json:"errors,omitempty"` // target id → why it cannot be read
	// Inline names the servers whose config holds what looks like a credential (env or header names).
	Inline map[string][]string `json:"inline,omitempty"`
}

// Result is what Apply did.
type Result struct {
	Plan
	Written []string `json:"written"` // target ids
	Backup  string   `json:"backup,omitempty"`
}

// Options locate the home and the hub.
type Options struct {
	Home, Hub string
	Now       func() time.Time
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// readTarget reads a config's servers.
func readTarget(t Target, b []byte) (map[string]Def, error) {
	if t.Flavor == "codex" {
		d, _, _, err := parseTOMLServers(b)
		return d, err
	}
	j, err := parseJSONServers(t.Flavor, b)
	return j.defs, err
}

// ReadAll reads every agent's servers, for Import.
func ReadAll(home string) (map[string]map[string]Def, map[string]string) {
	found, errs := map[string]map[string]Def{}, map[string]string{}
	for _, t := range Targets(home) {
		b, err := os.ReadFile(t.Path)
		if err == nil {
			var d map[string]Def
			if d, err = readTarget(t, b); err == nil {
				found[t.ID] = d
				continue
			}
		}
		errs[t.ID] = err.Error()
	}
	return found, errs
}

// Ensure loads the registry, seeding it from the agents' configs the first time.
func Ensure(o Options) (Registry, error) {
	r, _, err := ensure(o)
	return r, err
}

// ensure is Ensure, also saying whether it took in agents the registry did not know (adopt),
// which Apply saves.
func ensure(o Options) (Registry, bool, error) {
	r, exists, err := Load(o.Hub)
	if err != nil {
		return r, false, err
	}
	if exists {
		r, adopted := adopt(r, o.Home)
		return r, adopted, nil
	}
	found, _ := ReadAll(o.Home)
	r, _ = Import(r, found)
	return r, false, Save(o.Hub, r)
}

// adopt takes in agents the registry has never seen (one installed, or found at a new path,
// after the registry was made): the servers they already have stay theirs, and they get the
// servers every other agent has. Without it a new agent would lose all of its servers.
func adopt(r Registry, home string) (Registry, bool) {
	if len(r.Servers) == 0 {
		return r, false
	}
	targets := Targets(home)
	// The agents "every agent" means: known to the registry, with a config that exists.
	known := map[string]bool{}
	for _, t := range targets {
		if _, err := os.Stat(t.Path); err != nil {
			continue
		}
		for _, s := range r.Servers {
			if _, ok := s.Agents[t.ID]; ok {
				known[t.ID] = true
				break
			}
		}
	}
	changed := false
	for _, t := range targets {
		if known[t.ID] {
			continue
		}
		b, err := os.ReadFile(t.Path)
		if err != nil {
			continue
		}
		have, err := readTarget(t, b)
		if err != nil {
			continue
		}
		r, _ = Import(r, map[string]map[string]Def{t.ID: have})
		for name, s := range r.Servers {
			if _, ok := s.Agents[t.ID]; ok {
				continue
			}
			everyone := len(known) > 0
			for id := range known {
				if !s.Agents[id] {
					everyone = false
					break
				}
			}
			s.Agents[t.ID] = everyone && !s.Removed
			r.Servers[name] = s
		}
		changed = true
	}
	return r, changed
}

// want is what the target should hold for each registry server: nil to remove it. A server
// with no decision for this agent is left as the agent has it.
func want(r Registry, t Target) (map[string]*Def, []Change) {
	out := map[string]*Def{}
	var skipped []Change
	for name, s := range r.Servers {
		on, decided := s.Agents[t.ID]
		if !s.Removed && !decided {
			continue
		}
		if s.Removed || !on {
			out[name] = nil
			continue
		}
		d := s.For(t.ID)
		if !supports(t.Flavor, d) {
			out[name] = nil
			skipped = append(skipped, Change{Target: t.ID, Label: t.Label, Server: name, Op: "skip", Note: t.Label + " cannot run " + strings.ToUpper(d.kind()) + " servers"})
			continue
		}
		out[name] = &d
	}
	return out, skipped
}

func diff(t Target, have map[string]Def, w map[string]*Def) []Change {
	var out []Change
	for name, d := range w {
		h, has := have[name]
		switch {
		case d == nil && has:
			out = append(out, Change{Target: t.ID, Label: t.Label, Server: name, Op: "remove", Before: masked(h)})
		case d != nil && !has:
			out = append(out, Change{Target: t.ID, Label: t.Label, Server: name, Op: "add", After: masked(*d)})
		case d != nil && !Same(h, *d):
			out = append(out, Change{Target: t.ID, Label: t.Label, Server: name, Op: "change", Before: masked(h), After: masked(*d)})
		}
	}
	return out
}

func masked(d Def) *Def {
	m := Masked(Registry{Servers: map[string]Server{"x": {Def: d}}}).Servers["x"].Def
	return &m
}

// MakePlan compares the registry with every agent config.
func MakePlan(o Options) (Plan, error) {
	r, err := Ensure(o)
	if err != nil {
		return Plan{}, err
	}
	return planFor(o, r), nil
}

func planFor(o Options, r Registry) Plan {
	p := Plan{Targets: Targets(o.Home), Changes: []Change{}, Unmanaged: []Found{}, Errors: map[string]string{}, Inline: map[string][]string{}}
	for _, t := range p.Targets {
		b, err := os.ReadFile(t.Path)
		var have map[string]Def
		if err == nil {
			have, err = readTarget(t, b)
		}
		if err != nil {
			p.Errors[t.ID] = err.Error()
			continue
		}
		w, skipped := want(r, t)
		p.Changes = append(p.Changes, skipped...)
		p.Changes = append(p.Changes, diff(t, have, w)...)
		for name := range have {
			if _, ok := r.Servers[name]; !ok {
				p.Unmanaged = append(p.Unmanaged, Found{Target: t.ID, Server: name})
			}
		}
	}
	for name, s := range r.Servers {
		var keys []string
		for _, d := range append([]Def{s.Def}, mapValues(s.Override)...) {
			keys = append(keys, InlineSecrets(d)...)
		}
		if len(keys) > 0 {
			p.Inline[name] = uniq(keys)
		}
	}
	sort.Slice(p.Changes, func(i, j int) bool {
		a, b := p.Changes[i], p.Changes[j]
		if a.Server != b.Server {
			return a.Server < b.Server
		}
		return a.Target < b.Target
	})
	sort.Slice(p.Unmanaged, func(i, j int) bool {
		if p.Unmanaged[i].Server != p.Unmanaged[j].Server {
			return p.Unmanaged[i].Server < p.Unmanaged[j].Server
		}
		return p.Unmanaged[i].Target < p.Unmanaged[j].Target
	})
	return p
}

func mapValues(m map[string]Def) []Def {
	var out []Def
	for _, k := range sortedKeys(m) {
		out = append(out, m[k])
	}
	return out
}

func uniq(s []string) []string {
	sort.Strings(s)
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// BackupDays is how long the configs' backups stay in .rollback.
const BackupDays = 7

// ErrChanged: the agent kept rewriting its config while Covey tried to edit it.
var ErrChanged = errors.New("the agent's config kept changing; try again")

// Apply writes the registry into every agent config that differs, backing each one up first.
func Apply(o Options) (Result, error) {
	r, adopted, err := ensure(o)
	if err != nil {
		return Result{}, err
	}
	if adopted {
		if err := Save(o.Hub, r); err != nil {
			return Result{}, err
		}
	}
	now := o.now().UTC()
	res := Result{Written: []string{}}
	backup := filepath.Join(o.Hub, ".rollback", "mcp-"+now.Format("20060102T150405Z"))
	for _, t := range Targets(o.Home) {
		w, _ := want(r, t)
		wrote, err := applyTarget(t, w, backup)
		if err != nil {
			if res.Errors == nil {
				res.Errors = map[string]string{}
			}
			res.Errors[t.ID] = err.Error()
			continue
		}
		if wrote {
			res.Written = append(res.Written, t.ID)
			res.Backup = backup
		}
	}
	// Servers the owner removed are gone from every config that could be written.
	if len(res.Errors) == 0 {
		changed := false
		for name, s := range r.Servers {
			if s.Removed {
				delete(r.Servers, name)
				changed = true
			}
		}
		if changed {
			if err := Save(o.Hub, r); err != nil {
				return res, err
			}
		}
	}
	cleanBackups(o.Hub, now)
	plan := planFor(o, r)
	errs := res.Errors
	res.Plan = plan
	for k, v := range errs {
		res.Errors[k] = v
	}
	return res, nil
}

func applyTarget(t Target, w map[string]*Def, backupDir string) (bool, error) {
	path, err := filepath.EvalSymlinks(t.Path)
	if err != nil {
		return false, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		st, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		var out []byte
		if t.Flavor == "codex" {
			out, err = renderTOML(b, w)
		} else {
			out, err = renderJSON(t.Flavor, b, w)
		}
		if err != nil {
			return false, err
		}
		if bytes.Equal(out, b) {
			return false, nil
		}
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return false, err
		}
		bk := filepath.Join(backupDir, t.ID+"-"+filepath.Base(path))
		if _, err := os.Stat(bk); errors.Is(err, os.ErrNotExist) {
			if err := writeAtomic(bk, b, 0o600); err != nil {
				return false, err
			}
		}
		// Compare and swap: the agent may have rewritten its config since we read it.
		again, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		if !bytes.Equal(again, b) {
			continue
		}
		if err := writeAtomic(path, out, st.Mode().Perm()); err != nil {
			return false, fmt.Errorf("write %s: %w", t.Path, err)
		}
		return true, nil
	}
	return false, ErrChanged
}

func cleanBackups(hub string, now time.Time) {
	dirs, _ := filepath.Glob(filepath.Join(hub, ".rollback", "mcp-*"))
	for _, d := range dirs {
		ts, err := time.Parse("20060102T150405Z", strings.TrimPrefix(filepath.Base(d), "mcp-"))
		if err == nil && now.Sub(ts) > BackupDays*24*time.Hour {
			_ = os.RemoveAll(d)
		}
	}
}
