// The Agent Hub's MCP registry (~/.afzl-covey/mcp/servers.json): one list of MCP servers, seeded from every agent's own config, with a per-agent switch for each server.
package mcpreg

import (
	"covey/internal/fileutil"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// Def is what an MCP server is, in the same terms for every agent.
type Def struct {
	Type    string            `json:"type,omitempty"` // stdio (default with a command), http or sse
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// SecretEnv runs the command as `covey secret env NAME -- COMMAND ARGS`, so the values
	// come from the encrypted store and never sit in an agent's config.
	SecretEnv string `json:"secret_env,omitempty"`
}

func (d Def) kind() string {
	if d.Type != "" {
		return d.Type
	}
	if d.URL != "" {
		return "http"
	}
	return "stdio"
}

// normal drops what does not change a server's meaning (an empty map, a stdio type).
func (d Def) normal() Def {
	if d.Type == "stdio" && d.Command != "" {
		d.Type = ""
	}
	if d.Type == "" && d.URL != "" && d.Command == "" {
		d.Type = "http"
	}
	if len(d.Args) == 0 {
		d.Args = nil
	}
	if len(d.Env) == 0 {
		d.Env = nil
	}
	if len(d.Headers) == 0 {
		d.Headers = nil
	}
	return d
}

// Same says whether two definitions start the same server. A KeptValue matches any value.
func Same(a, b Def) bool {
	a, b = a.normal(), b.normal()
	a.Env, b.Env = kept(a.Env, b.Env), kept(b.Env, a.Env)
	a.Headers, b.Headers = kept(a.Headers, b.Headers), kept(b.Headers, a.Headers)
	return reflect.DeepEqual(a, b)
}

// KeptValue stands, in the registry, for a credential the agent's own config holds: Covey
// never copies it into the registry, and writes the agent's current value back.
const KeptValue = "${covey:kept}"

// kept is m with each KeptValue replaced by other's value for that key.
func kept(m, other map[string]string) map[string]string {
	var out map[string]string
	for k, v := range m {
		if out == nil {
			out = map[string]string{}
		}
		if v == KeptValue {
			o, ok := other[k]
			if !ok {
				continue // the agent has no value to keep
			}
			v = o
		}
		out[k] = v
	}
	return out
}

// HasKept says whether a definition needs a credential that only an agent's own config holds.
func HasKept(d Def) bool {
	for _, m := range []map[string]string{d.Env, d.Headers} {
		for _, v := range m {
			if v == KeptValue {
				return true
			}
		}
	}
	return false
}

// CommandLine is the program and arguments that start a local server.
func CommandLine(d Def) (string, []string) { return wrapSecret(d) }

// withoutSecrets replaces values that look like credentials with KeptValue.
func withoutSecrets(d Def) Def {
	keep := func(m map[string]string, header bool) map[string]string {
		if m == nil {
			return nil
		}
		out := map[string]string{}
		for k, v := range m {
			if v != "" && !strings.Contains(v, "${") && (secretish(k) || header && strings.EqualFold(k, "Authorization")) {
				v = KeptValue
			}
			out[k] = v
		}
		return out
	}
	d.Env, d.Headers = keep(d.Env, false), keep(d.Headers, true)
	return d
}

// Server is one registry entry.
type Server struct {
	Def
	// Agents says which agents get it (claude, codex, qwen, gemini, agy).
	Agents map[string]bool `json:"agents"`
	// Override keeps an agent's own definition where agents disagreed at import.
	Override map[string]Def `json:"override,omitempty"`
	// Before are the agents that loaded it themselves until Covey started servers on demand.
	Before map[string]bool `json:"before,omitempty"`
	// About says what it is for, in one line; agents choose by it.
	About string `json:"about,omitempty"`
	// Removed: the owner deleted it; the next apply takes it out of every agent, then it goes.
	Removed bool `json:"removed,omitempty"`
}

// For is the definition agent gets.
func (s Server) For(agent string) Def {
	if d, ok := s.Override[agent]; ok {
		return d
	}
	return s.Def
}

// Registry is ~/.afzl-covey/mcp/servers.json.
type Registry struct {
	Version int               `json:"version"`
	Servers map[string]Server `json:"servers"`
}

// Path is where the registry lives in a hub.
func Path(hub string) string { return filepath.Join(hub, "mcp", "servers.json") }

// Load reads the registry; a missing one is empty (Exists false).
func Load(hub string) (Registry, bool, error) {
	r := Registry{Version: 1, Servers: map[string]Server{}}
	b, err := os.ReadFile(Path(hub))
	if errors.Is(err, os.ErrNotExist) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, true, err
	}
	if r.Servers == nil {
		r.Servers = map[string]Server{}
	}
	return r, true, nil
}

// Save writes the registry (0600 in a 0700 folder).
func Save(hub string, r Registry) error {
	if err := os.MkdirAll(filepath.Dir(Path(hub)), 0o700); err != nil {
		return err
	}
	r.Version = 1
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(Path(hub), append(b, '\n'), 0o600)
}

// ValidName is a server name every agent's config can hold.
func ValidName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// Import adds every server the agents have that the registry does not, switched on for the
// agents that have it. Where agents define one differently, each keeps its own (Override).
func Import(r Registry, found map[string]map[string]Def) (Registry, []string) {
	if r.Servers == nil {
		r.Servers = map[string]Server{}
	}
	var added []string
	for _, agent := range sortedKeys(found) {
		for _, name := range sortedKeys(found[agent]) {
			def := withoutSecrets(found[agent][name])
			s, ok := r.Servers[name]
			if !ok {
				s = Server{Def: def.normal(), Agents: map[string]bool{}}
				added = append(added, name)
			}
			if _, known := s.Agents[agent]; known && ok {
				continue // the owner already decided for this agent
			}
			s.Agents[agent] = true
			if !Same(s.Def, def) {
				if s.Override == nil {
					s.Override = map[string]Def{}
				}
				s.Override[agent] = def.normal()
			}
			r.Servers[name] = s
		}
	}
	return r, added
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Masked is the registry with every env and header value replaced, for screens and peers.
func Masked(r Registry) Registry {
	out := Registry{Version: r.Version, Servers: map[string]Server{}}
	mask := func(m map[string]string) map[string]string {
		if m == nil {
			return nil
		}
		o := map[string]string{}
		for k := range m {
			o[k] = MaskValue
		}
		return o
	}
	for name, s := range r.Servers {
		s.Env, s.Headers = mask(s.Env), mask(s.Headers)
		if s.Override != nil {
			ov := map[string]Def{}
			for a, d := range s.Override {
				d.Env, d.Headers = mask(d.Env), mask(d.Headers)
				ov[a] = d
			}
			s.Override = ov
		}
		out.Servers[name] = s
	}
	return out
}

// MaskValue stands for a value a screen never sees; sent back, it keeps the stored one.
const MaskValue = "••••••"

// Unmask fills masked values in d from old.
func Unmask(d, old Def) Def {
	keep := func(m, o map[string]string) map[string]string {
		for k, v := range m {
			if v == MaskValue {
				m[k] = o[k]
			}
		}
		return m
	}
	d.Env, d.Headers = keep(d.Env, old.Env), keep(d.Headers, old.Headers)
	return d
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	return fileutil.WriteAtomic(path, b, mode)
}

// wrapSecret is the command line an agent runs for a server with SecretEnv.
func wrapSecret(d Def) (string, []string) {
	if d.SecretEnv == "" {
		return d.Command, d.Args
	}
	return "covey", append([]string{"secret", "env", d.SecretEnv, "--", d.Command}, d.Args...)
}

// unwrapSecret reads a `covey secret env NAME -- COMMAND ARGS` line back.
func unwrapSecret(d Def) Def {
	if filepath.Base(d.Command) != "covey" || len(d.Args) < 5 || d.Args[0] != "secret" || d.Args[1] != "env" || d.Args[3] != "--" {
		return d
	}
	d.SecretEnv, d.Command, d.Args = d.Args[2], d.Args[4], append([]string(nil), d.Args[5:]...)
	return d
}
