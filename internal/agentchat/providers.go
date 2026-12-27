// The agents Covey can run: built-in descriptions (Claude Code, Codex, Antigravity, Qwen Code, Gemini CLI, OpenCode) plus ACP agents the owner adds in providers.json, each found on the device's PATH.
package agentchat

import (
	"context"
	netprocess "covey/internal/netgw/process"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Protocols Covey speaks.
const (
	ProtoClaude = "claude" // Claude Code stream-json with the SDK control protocol
	ProtoCodex  = "codex"  // codex app-server (JSON-RPC)
	ProtoACP    = "acp"    // Agent Client Protocol over stdio
)

// Provider describes how to run one agent. Providers are data: an installed CLI is the plugin.
type Provider struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Protocol string   `json:"protocol"`
	Command  []string `json:"command"`            // program and arguments that speak Protocol
	Terminal []string `json:"terminal,omitempty"` // continue a session in a terminal; {id} is its ID
	Usage    []string `json:"usage,omitempty"`    // prints the account's limits
	// YOLO is the agent's own "approve everything" mode, if it has one.
	YOLO string `json:"yolo,omitempty"`
	// Env adds environment variables.
	Env map[string]string `json:"env,omitempty"`

	hold func() // releases what the account needs while the agent runs (a private keyring)
}

// finish releases what prepareAccount set up for the agent's lifetime.
func (p Provider) finish() {
	if p.hold != nil {
		p.hold()
	}
}

// ProviderStatus is a provider and whether this device can run it.
type ProviderStatus struct {
	Provider
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Custom    bool   `json:"custom,omitempty"`
}

// Builtin providers. Their commands are the CLIs' own structured modes; nothing is installed.
var Builtin = []Provider{
	{ID: "claude", Name: "Claude Code", Protocol: ProtoClaude, Command: []string{"claude"},
		Terminal: []string{"claude", "--resume", "{id}"}, YOLO: "bypassPermissions"},
	// Claude Code through Zed's ACP adapter (built on Anthropic's Agent SDK, updated with each
	// Claude Code release): a fallback when the stream-json protocol changes under Covey.
	{ID: "claude-acp", Name: "Claude Code (ACP adapter)", Protocol: ProtoACP, Command: []string{"claude-agent-acp"},
		Terminal: []string{"claude", "--resume", "{id}"}, YOLO: "bypassPermissions"},
	{ID: "codex", Name: "Codex", Protocol: ProtoCodex, Command: []string{"codex", "app-server"},
		Terminal: []string{"codex", "resume", "{id}"}, YOLO: "yolo"},
	{ID: "agy", Name: "Antigravity", Protocol: ProtoACP, Command: []string{"agy", "acp"},
		Terminal: []string{"agy", "--conversation", "{id}"}, Usage: []string{"agy", "usage"}},
	{ID: "qwen", Name: "Qwen Code", Protocol: ProtoACP, Command: []string{"qwen", "--acp"},
		Terminal: []string{"qwen", "--resume", "{id}"}, YOLO: "yolo"},
	{ID: "gemini", Name: "Gemini CLI", Protocol: ProtoACP, Command: []string{"gemini", "--acp"},
		Terminal: []string{"gemini", "--resume", "{id}"}, YOLO: "yolo"},
	{ID: "opencode", Name: "OpenCode", Protocol: ProtoACP, Command: []string{"opencode", "acp"},
		Terminal: []string{"opencode", "--session", "{id}"}},
}

// CustomProvidersFile is where the owner adds ACP agents (a JSON list of Provider).
func CustomProvidersFile(state string) string {
	return filepath.Join(state, "agentchat", "providers.json")
}

// Launcher builds the environment and PATH agents run with.
type Launcher struct {
	// NetworkState enables the device's managed process policy for this launcher.
	NetworkState string
	// Env returns the environment for agent processes (PATH included).
	Env func() []string
	// Shell is a POSIX shell used to start agents so scripts with `#!/usr/bin/env node` work
	// (on Android it is Termux's sh with termux-exec preloaded).
	Shell string
	// Deny, when it returns an error, stops every agent program from starting (a Server Agent
	// runs none: hub_custody.go). The Manager sets it.
	Deny func() error
	// BeforeStart runs right before an agent program starts, with its environment and path
	// (Covey renews the CLIs' update-check stamps there so they do not update themselves).
	BeforeStart func(env []string, program string)

	mu    sync.Mutex
	env   []string
	until time.Time
}

// Environ is the agents' environment (cached for two minutes).
func (l *Launcher) Environ() []string { return l.environ() }

func (l *Launcher) environ() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.env == nil || time.Now().After(l.until) {
		if l.Env != nil {
			l.env = l.Env()
		} else {
			l.env = os.Environ()
		}
		l.until = time.Now().Add(2 * time.Minute)
	}
	return l.env
}

func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}
	return ""
}

// lookPath finds a program in the agents' PATH.
func (l *Launcher) lookPath(name string) string {
	if strings.Contains(name, "/") {
		if st, err := os.Stat(name); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return name
		}
		return ""
	}
	for _, dir := range filepath.SplitList(envValue(l.environ(), "PATH")) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// command prepares an agent process in dir.
func (l *Launcher) command(ctx context.Context, p Provider, dir string, args ...string) (*exec.Cmd, error) {
	if l.Deny != nil {
		if err := l.Deny(); err != nil {
			return nil, err
		}
	}
	if len(p.Command) == 0 {
		return nil, errors.New("provider has no command")
	}
	if dir != "" {
		st, err := os.Stat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("folder %s does not exist", dir)
			}
			return nil, fmt.Errorf("cannot open folder %s: %w", dir, err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("%s is not a folder", dir)
		}
	}
	path := l.lookPath(p.Command[0])
	if path == "" {
		return nil, &NotInstalledError{Name: p.Name, Program: p.Command[0]}
	}
	argv := append(append([]string{path}, p.Command[1:]...), args...)
	if l.Shell != "" {
		argv = append([]string{l.Shell, "-c", `exec "$@"`, "sh"}, argv...)
	}
	program, wrapped, err := netprocess.ProcessCommand(l.NetworkState, argv[0], argv[1:])
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, program, wrapped...)
	cmd.Dir = dir
	env := append([]string(nil), l.environ()...)
	for k, v := range p.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = netprocess.SetProcessProxyEnv(env, netprocess.ProcessProxyAddress(l.NetworkState))
	if l.BeforeStart != nil {
		l.BeforeStart(env, path)
	}
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killGroup(cmd, true) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

// NotInstalledError means the agent's CLI is not on this device.
type NotInstalledError struct{ Name, Program string }

func (e *NotInstalledError) Error() string {
	return e.Name + " is not installed here (" + e.Program + " is not on PATH)"
}

// loadProviders returns the built-in providers with the owner's additions and overrides.
func loadProviders(state string) ([]Provider, map[string]bool) {
	list := append([]Provider(nil), Builtin...)
	custom := map[string]bool{}
	raw, err := os.ReadFile(CustomProvidersFile(state))
	if err != nil {
		return list, custom
	}
	var extra []Provider
	if json.Unmarshal(raw, &extra) != nil {
		return list, custom
	}
	for _, p := range extra {
		if p.ID == "" || len(p.Command) == 0 {
			continue
		}
		if p.Name == "" {
			p.Name = p.ID
		}
		if p.Protocol == "" {
			p.Protocol = ProtoACP
		}
		if p.Protocol != ProtoACP && p.Protocol != ProtoCodex && p.Protocol != ProtoClaude {
			continue
		}
		replaced := false
		for i := range list {
			if list[i].ID == p.ID {
				list[i], replaced = p, true
			}
		}
		if !replaced {
			list = append(list, p)
			custom[p.ID] = true
		}
	}
	return list, custom
}

// terminalCommand fills a provider's terminal command for a session ID.
func terminalCommand(p Provider, id string) []string {
	if len(p.Terminal) == 0 || id == "" {
		return nil
	}
	out := make([]string, len(p.Terminal))
	for i, a := range p.Terminal {
		out[i] = strings.ReplaceAll(a, "{id}", id)
	}
	return out
}
