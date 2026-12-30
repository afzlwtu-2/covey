package bootstrap

import (
	"context"
	netprocess "covey/internal/netgw/process"
	"covey/internal/selfexe"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// ErrTmuxUnavailable means the desktop has no tmux, so the app keeps its own terminal.
var ErrTmuxUnavailable = errors.New("tmux is not installed")

// ExternalTerminalRequest opens a shell, or a paired or saved device's SSH, in the user's own
// tmux instead of inside the Covey window.
type ExternalTerminalRequest struct {
	Remote *RemoteTerminalTarget `json:"remote,omitempty"`
	// Dir starts a local shell window in this directory instead of $HOME.
	Dir string `json:"dir,omitempty"`
	// Emulator overrides the terminal program used when no tmux client is attached, as a
	// command prefix such as "alacritty -e" (the tmux attach command follows it).
	Emulator string `json:"emulator,omitempty"`
}

type ExternalTerminalResult struct {
	Session string `json:"session"`
	Window  string `json:"window"`
	// ShownIn is "tmux_client" when an attached tmux client now shows the window, or
	// "new_terminal" when a terminal emulator was started to attach to it.
	ShownIn  string `json:"shown_in"`
	Emulator string `json:"emulator,omitempty"`
}

type terminalEmulator struct {
	name   string
	prefix []string
}

// knownEmulators run a command given after their prefix. xdg-terminal-exec follows the
// desktop's default terminal choice, so it comes first.
var knownEmulators = []terminalEmulator{
	{"xdg-terminal-exec", nil},
	{"x-terminal-emulator", []string{"-e"}},
	{"alacritty", []string{"-e"}},
	{"kitty", nil},
	{"foot", nil},
	{"ghostty", []string{"-e"}},
	{"wezterm", []string{"start", "--"}},
	{"konsole", []string{"-e"}},
	{"gnome-terminal", []string{"--"}},
	{"ptyxis", []string{"--"}},
	{"kgx", []string{"--"}},
	{"xfce4-terminal", []string{"-x"}},
	{"tilix", []string{"-e"}},
	{"terminator", []string{"-x"}},
	{"cosmic-term", []string{"-e"}},
	{"xterm", []string{"-e"}},
}

func emulatorPrefix(override string, lookPath func(string) (string, error)) ([]string, error) {
	if fields := strings.Fields(override); len(fields) > 0 {
		if _, err := lookPath(fields[0]); err != nil {
			return nil, fmt.Errorf("terminal %q is not installed", fields[0])
		}
		return fields, nil
	}
	if env := strings.Fields(os.Getenv("TERMINAL")); len(env) > 0 {
		if _, err := lookPath(env[0]); err == nil {
			if len(env) > 1 {
				return env, nil
			}
			for _, known := range knownEmulators {
				if known.name == filepath.Base(env[0]) {
					return append(env, known.prefix...), nil
				}
			}
			return append(env, "-e"), nil
		}
	}
	for _, known := range knownEmulators {
		if _, err := lookPath(known.name); err == nil {
			return append([]string{known.name}, known.prefix...), nil
		}
	}
	return nil, errors.New("no terminal emulator found; set one under Terminal settings")
}

type tmuxRow struct {
	activity int64
	name     string
}

// mostRecent parses "activity<TAB>session" rows and returns the most recently used session.
func mostRecent(out []byte) string {
	var rows []tmuxRow
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		activity, name, ok := strings.Cut(line, "\t")
		if !ok || name == "" {
			continue
		}
		n, _ := strconv.ParseInt(activity, 10, 64)
		rows = append(rows, tmuxRow{n, name})
	}
	if len(rows) == 0 {
		return ""
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].activity > rows[j].activity })
	return rows[0].name
}

// OpenExternalTerminal always uses the default tmux socket. It adds a window to the session
// the user is looking at (the most recently active attached client), or to their most recent
// session as `tmux attach` would pick, or starts the server as plain `tmux` does. When no
// client shows that session, it starts a terminal emulator attached to it.
func OpenExternalTerminal(ctx context.Context, stateDir string, request ExternalTerminalRequest) (ExternalTerminalResult, error) {
	var result ExternalTerminalResult
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return result, ErrTmuxUnavailable
	}
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		// The user's default socket, even when Covey itself runs inside another tmux server.
		if !strings.HasPrefix(kv, "TMUX=") && !strings.HasPrefix(kv, "TMUX_PANE=") {
			env = append(env, kv)
		}
	}
	tmux := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, tmuxBin, args...)
		cmd.Env = env
		return cmd
	}
	home, _ := os.UserHomeDir()
	startDir := home
	if request.Remote == nil && strings.TrimSpace(request.Dir) != "" {
		dir := strings.TrimSpace(request.Dir)
		if dir == "~" && home != "" {
			dir = home
		} else if strings.HasPrefix(dir, "~/") && home != "" {
			dir = filepath.Join(home, dir[2:])
		}
		dir = filepath.Clean(dir)
		info, statErr := os.Stat(dir)
		if statErr != nil || !info.IsDir() {
			return result, fmt.Errorf("folder %s is no longer available", dir)
		}
		startDir = dir
	}

	session, attached := "", false
	if out, err := tmux("list-clients", "-F", "#{client_activity}\t#{session_name}").Output(); err == nil {
		if session = mostRecent(out); session != "" {
			attached = true
		}
	}
	if session == "" {
		if out, err := tmux("list-sessions", "-F", "#{session_activity}\t#{session_name}").Output(); err == nil {
			session = mostRecent(out)
		}
	}
	var emulator []string
	if !attached {
		if emulator, err = emulatorPrefix(request.Emulator, exec.LookPath); err != nil {
			return result, err
		}
	}

	var command []string
	name := ""
	var delivered <-chan error
	cleanup := func() {}
	if remote := request.Remote; remote != nil {
		name = tmuxWindowName(remote.Name)
		var program string
		var args []string
		script := runSSHInPane
		if remote.SSHHost != "" || remote.GuestSession != "" {
			program, args, delivered, cleanup, err = prepareSavedTerminal(stateDir, *remote)
		} else {
			script = reconnectSSHInPane
			// Host keys stay with the Covey terminal's, under db.<id>.
			terminalHome := filepath.Join(filepath.Clean(stateDir), "terminal", "home")
			if err = os.MkdirAll(filepath.Join(terminalHome, ".ssh"), 0o700); err == nil {
				program, args, err = agentSSHCommand(stateDir, terminalHome, *remote)
			}
		}
		if err != nil {
			return result, err
		}
		command = append([]string{"/bin/sh", "-c", script, "covey", "/bin/sh", program}, args...)
	}
	policy, err := netprocess.LoadProcessPolicy(stateDir)
	if err != nil {
		cleanup()
		return result, err
	}
	if policy.Linux != "off" || policy.Proxy {
		if len(command) == 0 {
			shell := "/bin/sh"
			if out, err := tmux("show-option", "-gv", "default-shell").Output(); err == nil && filepath.IsAbs(strings.TrimSpace(string(out))) {
				shell = strings.TrimSpace(string(out))
			}
			command = []string{shell, "-l"}
		}
		core, exeErr := selfexe.Path()
		if exeErr != nil {
			cleanup()
			return result, exeErr
		}
		command = append([]string{core, "--state", stateDir, "network-process", "run", "--"}, command...)
	}

	place := func(args ...string) []string {
		if name != "" {
			args = append(args, "-n", name)
		}
		if startDir != "" {
			// tmux expands formats in -c, including # in directory names.
			args = append(args, "-c", strings.ReplaceAll(startDir, "#", "##"))
		}
		if len(command) > 0 {
			args = append(append(args, "--"), command...)
		}
		return args
	}
	var out []byte
	if session != "" {
		// Without -d the new window becomes current, so an attached client switches to it.
		out, err = tmux(place("new-window", "-P", "-F", "#{window_id}", "-t", "="+session+":")...).CombinedOutput()
	} else {
		// No server yet: start it as plain `tmux` would, with tmux's default session name.
		out, err = tmux(place("new-session", "-d", "-P", "-F", "#{window_id}\t#{session_name}")...).CombinedOutput()
	}
	if err != nil {
		cleanup()
		return result, fmt.Errorf("open tmux window: %w: %s", err, strings.TrimSpace(string(out)))
	}
	window, created, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
	if session == "" {
		session = created
	}
	result.Session, result.Window = session, window
	if delivered != nil {
		if err = waitSavedTerminal(ctx, delivered); err != nil {
			cleanup()
			_ = tmux("kill-window", "-t", result.Window).Run()
			return result, fmt.Errorf("start SSH tab: %w", err)
		}
	}
	if attached {
		result.ShownIn = "tmux_client"
		return result, nil
	}
	launch := append(append([]string{}, emulator...), tmuxBin, "attach-session", "-t", "="+session)
	cmd := exec.Command(launch[0], launch[1:]...)
	cmd.Env, cmd.Dir = env, startDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return result, fmt.Errorf("start %s: %w (the window waits in tmux session %q)", launch[0], err, session)
	}
	_ = cmd.Process.Release()
	result.ShownIn, result.Emulator = "new_terminal", launch[0]
	return result, nil
}
