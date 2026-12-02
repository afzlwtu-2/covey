package agents

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Provider is an agent Covey can launch over ACP (stdio).
type Provider struct {
	ID      string
	Label   string
	Command string
	Args    []string
	Package string // npm package that provides Command ("" when not on npm)
}

// DefaultProviders is the registry of docs/AGENTS_ACP.md.
var DefaultProviders = []Provider{
	{ID: "qwen", Label: "Qwen Code", Command: "qwen", Args: []string{"--acp"}, Package: "@qwen-code/qwen-code"},
	{ID: "gemini", Label: "Gemini CLI", Command: "gemini", Args: []string{"--experimental-acp"}, Package: "@google/gemini-cli"},
	{ID: "codex", Label: "Codex", Command: "codex-acp", Package: "@agentclientprotocol/codex-acp"},
	{ID: "claude", Label: "Claude", Command: "claude-agent-acp", Package: "@agentclientprotocol/claude-agent-acp"},
	{ID: "agy", Label: "Antigravity", Command: "agy", Args: []string{"acp"}},
}

// ProviderInfo is one entry of GET providers.
type ProviderInfo struct {
	ID              string      `json:"id"`
	Label           string      `json:"label"`
	Installed       bool        `json:"installed"`
	Enabled         bool        `json:"enabled"`
	Ready           bool        `json:"ready"`
	Version         string      `json:"version"`
	ProtocolVersion int         `json:"protocolVersion"`
	Modes           []NamedItem `json:"modes"`
	Models          []NamedItem `json:"models"`
	Message         string      `json:"message"`
}

type NamedItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v
		}
	}
	return ""
}

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

// lookPathIn resolves a command on the launch environment's PATH (not the daemon's own).
func lookPathIn(cmd string, env []string) string {
	isExec := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
	}
	if strings.Contains(cmd, "/") {
		if isExec(cmd) {
			return cmd
		}
		return ""
	}
	for _, dir := range filepath.SplitList(envValue(env, "PATH")) {
		if dir == "" {
			continue
		}
		if p := filepath.Join(dir, cmd); isExec(p) {
			return p
		}
	}
	return ""
}

// execTarget returns what to execute for a script whose `#!` interpreter does not exist on this
// system (Android has no /usr/bin/env; Termux normally rewrites that inside libc, which Go's exec
// bypasses): the interpreter found on the launch PATH, with the script as its first argument.
// Binaries and scripts with a working interpreter run as they are.
func execTarget(bin string, args []string, env []string) (string, []string) {
	f, err := os.Open(bin)
	if err != nil {
		return bin, args
	}
	head := make([]byte, 256)
	n, _ := f.Read(head)
	f.Close()
	if n < 2 || string(head[:2]) != "#!" {
		return bin, args
	}
	line, _, _ := strings.Cut(string(head[2:n]), "\n")
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return bin, args
	}
	if st, err := os.Stat(fields[0]); err == nil && !st.IsDir() {
		return bin, args
	}
	interp, rest := filepath.Base(fields[0]), fields[1:]
	if interp == "env" {
		if len(rest) > 0 && rest[0] == "-S" {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			return bin, args
		}
		interp, rest = rest[0], rest[1:]
	}
	p := lookPathIn(interp, env)
	if p == "" {
		return bin, args
	}
	argv := append(append(append([]string{}, rest...), bin), args...)
	return p, argv
}

// DesktopLaunchEnv is the user environment with the usual per-user tool directories added to
// PATH: a systemd user service starts with a minimal PATH that misses npm, nvm and ~/.local/bin.
func DesktopLaunchEnv() []string {
	env := os.Environ()
	home, _ := os.UserHomeDir()
	path := filepath.SplitList(envValue(env, "PATH"))
	var extra []string
	if home != "" {
		extra = append(extra,
			filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"),
			filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".volta", "bin"), filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".local", "share", "pnpm"))
		for _, pattern := range []string{
			filepath.Join(home, ".local", "share", "nvm", "*", "bin"),
			filepath.Join(home, ".nvm", "versions", "node", "*", "bin"),
			filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin"),
		} {
			m, _ := filepath.Glob(pattern)
			slices.Sort(m)
			slices.Reverse(m) // newest-looking version first
			extra = append(extra, m...)
		}
	}
	extra = append(extra, "/usr/local/bin", "/usr/bin", "/bin")
	for _, d := range extra {
		if st, err := os.Stat(d); err == nil && st.IsDir() && !slices.Contains(path, d) {
			path = append(path, d)
		}
	}
	return setEnv(env, "PATH", strings.Join(path, string(os.PathListSeparator)))
}

func installHint(p Provider) string {
	termux := runtime.GOOS == "android"
	switch {
	case p.ID == "claude" && termux:
		return "Not available on Android yet"
	case p.Package != "":
		return "Not installed. Switch it on in Manage agents to install it"
	case p.ID == "agy":
		return "Not installed. Install the Antigravity CLI (agy) and sign in once in a terminal"
	}
	return "Not installed (" + p.Command + " not found on PATH)"
}

type versionEntry struct {
	version string
	mod     time.Time
	at      time.Time
}

type versionCache struct {
	mu sync.Mutex
	m  map[string]versionEntry
}

const versionTTL = 10 * time.Minute

// version runs `<bin> --version` with no stdin and a short timeout; cached per binary.
func (vc *versionCache) version(ctx context.Context, bin string, env []string) string {
	st, err := os.Stat(bin)
	if err != nil {
		return ""
	}
	vc.mu.Lock()
	if e, ok := vc.m[bin]; ok && e.mod.Equal(st.ModTime()) && time.Since(e.at) < versionTTL {
		vc.mu.Unlock()
		return e.version
	}
	vc.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	target, argv := execTarget(bin, []string{"--version"}, env)
	cmd := exec.CommandContext(cctx, target, argv...)
	cmd.Env = env
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = time.Second
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killGroup(cmd, true) }
	_ = cmd.Run()
	v := clipText(firstLine(out.String()), 80)
	if cctx.Err() != nil {
		v = ""
	}
	vc.mu.Lock()
	if vc.m == nil {
		vc.m = map[string]versionEntry{}
	}
	vc.m[bin] = versionEntry{version: v, mod: st.ModTime(), at: time.Now()}
	vc.mu.Unlock()
	return v
}
