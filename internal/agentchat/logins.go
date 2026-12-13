// Extra agent sign-ins: a wrapper command (Claude through the owner's `ch run --`) or a separate configuration folder per login (CLAUDE_CONFIG_DIR, CODEX_HOME), so several logins of one agent run side by side.
package agentchat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Login is one extra sign-in of an agent.
type Login struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// Command replaces the agent's program: ["ch", "run", "--"] runs `ch run -- <claude args>`.
	Command []string `json:"command,omitempty"`
	// ConfigDir is the login's own configuration folder (CLAUDE_CONFIG_DIR for Claude Code,
	// CODEX_HOME for Codex); sign in once there from a terminal.
	ConfigDir string            `json:"config_dir,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	// Usage prints the login's limits as JSON: {"five_hour"|"seven_day": {"used_percent",
	// "resets_at"}} (what `ch usage --json` prints), for logins the agent cannot report itself.
	Usage    []string `json:"usage,omitempty"`
	Detected bool     `json:"detected,omitempty"` // found on this device, not saved
}

var loginNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,47}$`)

// configDirEnv names the variable that points each agent at another configuration folder.
var configDirEnv = map[string]string{"claude": "CLAUDE_CONFIG_DIR", "claude-acp": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "qwen": "QWEN_HOME"}

// loginFamily is the agent whose logins a provider shares (the ACP adapter runs Claude Code).
func loginFamily(provider string) string {
	if provider == "claude-acp" {
		return "claude"
	}
	return provider
}

func (m *Manager) checkLogin(l Login) error {
	if _, err := m.provider(l.Provider); err != nil {
		return fmt.Errorf("%w: unknown agent %q for login %q", ErrBadRequest, l.Provider, l.Name)
	}
	if !loginNameRE.MatchString(l.Name) {
		return fmt.Errorf("%w: a login name is up to 48 letters, digits and . _ @ -", ErrBadRequest)
	}
	if len(l.Command) == 0 && l.ConfigDir == "" {
		return fmt.Errorf("%w: login %q needs a command or a configuration folder", ErrBadRequest, l.Name)
	}
	if l.ConfigDir != "" && configDirEnv[l.Provider] == "" {
		return fmt.Errorf("%w: %s has no configuration-folder setting", ErrBadRequest, l.Provider)
	}
	for k := range l.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			return fmt.Errorf("%w: bad environment variable name in login %q", ErrBadRequest, l.Name)
		}
	}
	return nil
}

// logins are the saved logins plus ones detected on this device: the owner's Claude login
// handoff (`ch`, with ~/.config/claude-handoff/config.json) as Claude login "ch".
func (m *Manager) logins(set Settings) []Login {
	out := append([]Login(nil), set.Logins...)
	home := envValue(m.Launcher.environ(), "HOME")
	has := func(provider, name string) bool {
		for _, l := range out {
			if l.Provider == provider && l.Name == name {
				return true
			}
		}
		return false
	}
	if !has("claude", "ch") && m.Launcher.lookPath("ch") != "" {
		if _, err := os.Stat(filepath.Join(home, ".config", "claude-handoff", "config.json")); err == nil {
			out = append(out, Login{Provider: "claude", Name: "ch", Command: []string{"ch", "run", "--"},
				Usage: []string{"ch", "usage", "--json"}, Detected: true})
		}
	}
	return out
}

func (m *Manager) login(provider, name string) *Login {
	if name == "" {
		return nil
	}
	for _, l := range m.logins(m.Settings()) {
		if l.Provider == loginFamily(provider) && l.Name == name {
			return &l
		}
	}
	return nil
}

// applyLogin returns p set up to run as login l.
func (m *Manager) applyLogin(p Provider, l Login) Provider {
	if p.ID == "claude-acp" && len(l.Command) > 0 {
		// The adapter starts Claude Code itself: give it a launcher that runs the login's command.
		if script, err := m.loginLauncher(l); err == nil {
			p.Env = withEnv(p.Env, map[string]string{"CLAUDE_CODE_EXECUTABLE": script})
			if len(p.Terminal) > 0 {
				p.Terminal = append([]string{script}, p.Terminal[1:]...)
			}
		}
		l.Command = nil
	}
	if len(l.Command) > 0 {
		cmd := append([]string(nil), l.Command...)
		p.Command = append(cmd, p.Command[1:]...)
	}
	extra := map[string]string{}
	for k, v := range l.Env {
		extra[k] = v
	}
	if l.ConfigDir != "" {
		dir := l.ConfigDir
		if rest, ok := strings.CutPrefix(dir, "~/"); ok {
			dir = filepath.Join(envValue(m.Launcher.environ(), "HOME"), rest)
		}
		extra[configDirEnv[p.ID]] = dir
	}
	if len(extra) > 0 {
		p.Env = withEnv(p.Env, extra)
	}
	if len(p.Terminal) > 0 {
		// Continuing in a terminal runs the same login.
		term := []string{}
		if len(extra) > 0 {
			term = append(term, "env")
			for k, v := range extra {
				term = append(term, k+"="+v)
			}
		}
		if len(l.Command) > 0 {
			term = append(append(term, l.Command...), p.Terminal[1:]...)
		} else {
			term = append(term, p.Terminal...)
		}
		p.Terminal = term
	}
	return p
}

// loginUsage runs a login's usage command and reads its windows.
func (m *Manager) loginUsage(ctx context.Context, l Login) ([]Limit, error) {
	cmd, err := m.Launcher.command(ctx, Provider{ID: l.Provider, Name: l.Name, Command: l.Usage[:1]},
		envValue(m.Launcher.environ(), "HOME"), l.Usage[1:]...)
	if err != nil {
		return nil, err
	}
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s failed", strings.Join(l.Usage, " "))
	}
	var raw map[string]*struct {
		Used     float64 `json:"used_percent"`
		ResetsAt string  `json:"resets_at"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("%s printed no JSON", strings.Join(l.Usage, " "))
	}
	names := map[string]string{"five_hour": "5h", "seven_day": "week", "seven_day_opus": "week · Opus", "seven_day_sonnet": "week · Sonnet"}
	var out []Limit
	for _, key := range []string{"five_hour", "seven_day", "seven_day_opus", "seven_day_sonnet"} {
		w := raw[key]
		if w == nil {
			continue
		}
		l := Limit{Window: names[key], UsedPercent: w.Used}
		if t, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil {
			l.ResetsAt = t.Unix()
		}
		out = append(out, l)
	}
	return out, nil
}

// loginLauncher writes STATE/agentchat/bin/<agent>-<login>, a script that runs the login's
// command with the arguments it is given.
func (m *Manager) loginLauncher(l Login) (string, error) {
	path := filepath.Join(m.State, "agentchat", "bin", l.Provider+"-"+l.Name)
	argv := append([]string(nil), l.Command...)
	if abs := m.Launcher.lookPath(argv[0]); abs != "" {
		argv[0] = abs
	}
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	body := "#!/bin/sh\n# Written by Covey: runs Claude Code through the " + l.Name + " login.\nexec " + strings.Join(quoted, " ") + ` "$@"` + "\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == body {
		return path, nil
	}
	if err := os.WriteFile(path+".tmp", []byte(body), 0o700); err != nil {
		return "", err
	}
	return path, os.Rename(path+".tmp", path)
}
