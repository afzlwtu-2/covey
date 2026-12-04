package agents

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// launchTool is the command-line tool an ACP adapter runs underneath, and the variable that
// tells the adapter where it is. A launch command replaces it, so the agent starts the way the
// user's terminal starts it: through a proxy, a gateway or a login wrapper that sets its own
// environment for each run.
type launchTool struct {
	Command string // the tool's name in the user's shell
	Env     string // the adapter's variable naming the executable
}

var launchTools = map[string]launchTool{
	"claude": {Command: "claude", Env: "CLAUDE_CODE_EXECUTABLE"},
	"codex":  {Command: "codex", Env: "CODEX_PATH"},
}

const maxLaunchCommand = 1024

type localKey struct{}

// WithLocal marks a request from this device's own app (the loopback gateway). Only such
// requests may change launch commands: a launch command runs as this user on every session,
// so a paired device must not be able to set one.
func WithLocal(ctx context.Context) context.Context { return context.WithValue(ctx, localKey{}, true) }

func isLocal(ctx context.Context) bool { v, _ := ctx.Value(localKey{}).(bool); return v }

func validLaunchCommand(cmd string) bool {
	return len(cmd) <= maxLaunchCommand && !strings.ContainsAny(cmd, "\n\r\x00")
}

// launchWrapper writes the script that runs a launch command with the adapter's arguments, and
// returns its path. The command is the user's own shell text, run by /bin/sh.
func (m *Manager) launchWrapper(id, command string) (string, error) {
	dir := filepath.Join(m.opts.StateDir, "agents", "launch")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, id)
	body := []byte("#!/bin/sh\n# Written by Covey from Agents → Manage → " + id + " → Launch command.\nexec " + command + " \"$@\"\n")
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, body) {
		return p, nil
	}
	tmp := p + ".tmp." + newID()[:6]
	if err := os.WriteFile(tmp, body, 0o700); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return p, nil
}

var (
	homeVar     = regexp.MustCompile(`\$\{?HOME\}?`)
	argsToken   = regexp.MustCompile(`\s*(\$argv|"\$argv"|"\$@"|\$@|"\$\*"|\$\*)\s*$`)
	aliasQuoted = regexp.MustCompile("(?:aliased to|alias for) [`']?(.+?)[`']?$")
)

// shellLaunchCommand finds how the user's login shell runs a tool when the shell wraps it (a
// fish function, or a bash/zsh alias or function that passes its arguments on), and returns
// that command without the arguments. "" when the shell runs the plain executable.
func (m *Manager) shellLaunchCommand(ctx context.Context, tool string) string {
	if m.goos() != "linux" || m.opts.Env == nil {
		return ""
	}
	// The terminal's shell ($SHELL) and the account's login shell can differ (a zsh terminal on
	// a fish account): the first one that wraps the tool wins.
	shells := []string{envValue(m.opts.Env(), "SHELL")}
	if u, err := os.ReadFile("/etc/passwd"); err == nil {
		shells = append(shells, loginShell(string(u), os.Getuid()))
	}
	seen := map[string]bool{}
	for _, shell := range shells {
		if shell == "" || seen[shell] {
			continue
		}
		seen[shell] = true
		if c := m.shellDefinition(ctx, shell, tool); c != "" {
			return c
		}
	}
	return ""
}

func (m *Manager) shellDefinition(ctx context.Context, shell, tool string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch filepath.Base(shell) {
	case "fish":
		cmd = exec.CommandContext(ctx, shell, "-c", "functions "+tool)
	case "bash", "zsh":
		cmd = exec.CommandContext(ctx, shell, "-ic", "type "+tool)
	default:
		return ""
	}
	cmd.Env = m.opts.Env()
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseShellDefinition(string(out), envValue(m.opts.Env(), "HOME"))
}

func loginShell(passwd string, uid int) string {
	for line := range strings.SplitSeq(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 7 && f[2] == strconv.Itoa(uid) {
			return f[6]
		}
	}
	return ""
}

// parseShellDefinition takes `functions NAME` (fish) or `type NAME` (bash, zsh) output and
// returns the command the definition runs with the caller's arguments, or "".
func parseShellDefinition(out, home string) string {
	var pick string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if m := aliasQuoted.FindStringSubmatch(line); m != nil {
			pick = strings.TrimSpace(m[1])
			break
		}
		if argsToken.MatchString(line) {
			pick = strings.TrimSpace(argsToken.ReplaceAllString(line, ""))
			break
		}
	}
	pick = strings.TrimPrefix(pick, "exec ")
	pick = strings.TrimPrefix(pick, "command ")
	if pick == "" || strings.ContainsAny(pick, ";|&<>`") {
		return ""
	}
	if home != "" {
		pick = homeVar.ReplaceAllString(pick, home)
		if strings.HasPrefix(pick, "~/") {
			pick = home + pick[1:]
		}
	}
	return pick
}
