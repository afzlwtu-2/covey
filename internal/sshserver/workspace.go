package sshserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const WorkspaceExec = "covey-tmux-workspace-v1"

type workspacePeerKey struct{}

// The workspace is the host's own tmux: a paired device's terminal joins the session already
// running there (the most recently used one), and Files follows the same panes. Only a peer
// with an Agent SSH grant, which already has a shell as this user, reaches it.
func validWorkspacePeer(peer string) bool {
	return len(peer) == 64 && strings.Trim(peer, "0123456789abcdef") == ""
}

// defaultWorkspaceSession is what the host's own terminal calls its session: Covey's Android
// terminal opens "main"; tmux on its own names the first session "0".
func defaultWorkspaceSession() string {
	if runtime.GOOS == "android" {
		return "main"
	}
	return "0"
}

func workspaceTmuxArgs(home string) []string {
	if runtime.GOOS == "android" {
		// Keep Covey's terminal configuration if this request starts the server.
		return []string{"-f", filepath.Join(home, ".tmux.conf")}
	}
	return nil
}

func WorkspaceSupported(state string) bool {
	if runtime.GOOS == "android" {
		shell, _ := ResolveShell(state)
		if shell == "" {
			return false
		}
		entry, err := os.Stat(filepath.Join(filepath.Dir(shell), "tmux"))
		return err == nil && entry.Mode().IsRegular() && entry.Mode()&0111 != 0
	}
	_, err := exec.LookPath("tmux")
	return err == nil
}

func runWorkspace(ctx context.Context, state, peer string, args ...string) ([]byte, error) {
	if !validWorkspacePeer(peer) || !WorkspaceSupported(state) {
		return nil, errors.New("tmux workspace is unavailable")
	}
	shell, home := ResolveShell(state)
	return runTmux(ctx, shell, home, args...)
}

func runTmux(ctx context.Context, shell, home string, args ...string) ([]byte, error) {
	args = append(workspaceTmuxArgs(home), args...)
	var cmd *exec.Cmd
	if runtime.GOOS == "android" {
		quoted := make([]string, 0, len(args))
		for _, arg := range args {
			quoted = append(quoted, "'"+strings.ReplaceAll(arg, "'", "'\"'\"'")+"'")
		}
		cmd = exec.CommandContext(ctx, shell)
		cmd.Env = append(os.Environ(), "SSH_ORIGINAL_COMMAND=exec tmux "+strings.Join(quoted, " "))
	} else {
		cmd = exec.CommandContext(ctx, "tmux", args...)
	}
	cmd.Dir, cmd.WaitDelay = home, time.Second
	return cmd.Output()
}

// lookSystemdRun is replaced in tests, which must not start scopes on the real desktop.
var lookSystemdRun = func() (string, error) { return exec.LookPath("systemd-run") }

// startWorkspaceServer starts the default session. On Linux the tmux server must not live in
// the agent service's cgroup, or restarting the agent would end the user's whole tmux.
func startWorkspaceServer(ctx context.Context, shell, home string, args ...string) error {
	args = append([]string{"new-session", "-d", "-s", defaultWorkspaceSession()}, args...)
	if runtime.GOOS == "linux" {
		if systemdRun, err := lookSystemdRun(); err == nil {
			cmd := exec.CommandContext(ctx, systemdRun, append([]string{"--user", "--scope", "--quiet", "--collect", "--", "tmux"}, args...)...)
			cmd.Dir, cmd.WaitDelay = home, time.Second
			if cmd.Run() == nil {
				return nil
			}
		}
	}
	_, err := runTmux(ctx, shell, home, args...)
	return err
}

// pickWorkspaceSession returns the id of the most recently used session in list-sessions
// output (`#{session_id}\t#{session_last_attached}\t#{session_activity}\t#{session_name}`),
// skipping the single-window views Covey links for its own SSH tabs.
func pickWorkspaceSession(out string) string {
	best, bestAttached, bestActivity := "", int64(-1), int64(-1)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.SplitN(line, "\t", 4)
		if len(fields) != 4 || !validSessionID(fields[0]) || strings.HasPrefix(fields[3], "covey-ssh-") {
			continue
		}
		attached, _ := strconv.ParseInt(fields[1], 10, 64)
		activity, _ := strconv.ParseInt(fields[2], 10, 64)
		if attached > bestAttached || attached == bestAttached && activity > bestActivity {
			best, bestAttached, bestActivity = fields[0], attached, activity
		}
	}
	return best
}

func validSessionID(id string) bool {
	return len(id) > 1 && id[0] == '$' && strings.Trim(id[1:], "0123456789") == ""
}

// workspaceAttachCommand is the shell command for a paired device's terminal: attach to the
// session the user last used here, starting the default one when no tmux is running.
func workspaceAttachCommand(ctx context.Context, shell, home, peer string) (string, error) {
	list := func() string {
		out, _ := runTmux(ctx, shell, home, "list-sessions", "-F",
			"#{session_id}\t#{session_last_attached}\t#{session_activity}\t#{session_name}")
		return pickWorkspaceSession(string(out))
	}
	id := list()
	if id == "" {
		err := startWorkspaceServer(ctx, shell, home)
		if id = list(); id == "" {
			if err == nil {
				err = errors.New("no tmux session")
			}
			return "", fmt.Errorf("start the terminal workspace: %w", err)
		}
	}
	// A session id ($N) and a peer ID (hex) need no quoting beyond single quotes in sh or fish.
	// The client carries its device, so Files opens the folder of the pane that device shows.
	return "exec env " + workspacePeerEnv + "='" + peer + "' tmux attach-session -t '" + id + "'", nil
}

// WorkspaceDirectories lists the folders of the workspace's panes. The current one is the pane
// that peer's own terminal shows (its tmux client carries COVEY_WORKSPACE_PEER), else the
// pane tmux itself calls current.
func WorkspaceDirectories(ctx context.Context, state, peer string) WorkspacePaths {
	out, err := runWorkspace(ctx, state, peer,
		"list-panes", "-a", "-F", "P#{pane_id}\t#{q:pane_current_path}", ";",
		"list-clients", "-F", "L#{client_pid}\t#{pane_id}\t#{client_activity}", ";",
		"display-message", "-p", "D#{pane_id}",
	)
	if err != nil && len(out) == 0 {
		return WorkspacePaths{}
	}
	return workspaceDirectories(string(out), peer)
}

// workspaceDirectories reads the output of WorkspaceDirectories' tmux commands.
func workspaceDirectories(out, peer string) WorkspacePaths {
	var panes strings.Builder
	current, fallback := "", ""
	var newest int64 = -1
	for _, line := range strings.SplitAfter(out, "\n") {
		switch {
		case strings.HasPrefix(line, "P"):
			panes.WriteString(line)
		case strings.HasPrefix(line, "D%"):
			fallback = strings.TrimSpace(line[1:])
		case strings.HasPrefix(line, "L"):
			f := strings.Split(strings.TrimSpace(line[1:]), "\t")
			if len(f) != 3 {
				continue
			}
			pid, _ := strconv.Atoi(f[0])
			activity, _ := strconv.ParseInt(f[2], 10, 64)
			if pid > 0 && activity > newest && clientPeer(pid) == peer {
				current, newest = f[1], activity
			}
		}
	}
	if current == "" {
		current = fallback
	}
	return ParseWorkspacePaths("C"+current+"\tshown\n"+panes.String(), "shown")
}

// workspacePeerEnv names the paired device a workspace tmux client belongs to.
const workspacePeerEnv = "COVEY_WORKSPACE_PEER"

// clientPeer reads which paired device started a tmux client (empty for any other client).
var clientPeer = func(pid int) string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return ""
	}
	for _, kv := range strings.Split(string(raw), "\x00") {
		if v, ok := strings.CutPrefix(kv, workspacePeerEnv+"="); ok {
			return v
		}
	}
	return ""
}

func WorkspaceOpenDirectory(ctx context.Context, state, peer string, directory *os.File) error {
	// tmux starts the pane in the authorized directory inode, even if a name is moved.
	path := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), directory.Fd())
	out, err := runWorkspace(ctx, state, peer, "display-message", "-p", "#{session_id}")
	session := strings.TrimSpace(string(out))
	if err != nil || session == "" {
		shell, home := ResolveShell(state)
		if err = startWorkspaceServer(ctx, shell, home, "-c", path); err == nil {
			awaitWorkspacePane(ctx, state, peer, path)
			return nil
		}
		// Another connection may have created the workspace while this request started.
		session = "=" + defaultWorkspaceSession()
	}
	if _, err = runWorkspace(ctx, state, peer, "new-window", "-t", session+":", "-c", path); err == nil {
		awaitWorkspacePane(ctx, state, peer, path)
	}
	return err
}

// awaitWorkspacePane waits a moment until a pane is in the folder just opened: tmux answers
// before the new shell has changed to it, and Files, which asks next, would show no folder.
func awaitWorkspacePane(ctx context.Context, state, peer, path string) {
	folder, err := os.Readlink(path)
	if err != nil {
		return
	}
	for i := 0; i < 20 && ctx.Err() == nil; i++ {
		if slices.Contains(WorkspaceDirectories(ctx, state, peer).Paths, folder) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

type WorkspacePaths struct {
	Current string   `json:"current,omitempty"`
	Client  string   `json:"client,omitempty"`
	Paths   []string `json:"paths,omitempty"`
}

func ParseWorkspacePaths(out, tty string) WorkspacePaths {
	var result WorkspacePaths
	var active string
	seen := map[string]bool{}
	var row strings.Builder
	escaped := false
	for _, char := range out {
		if escaped {
			row.WriteRune(char)
			escaped = false
			continue
		}
		switch char {
		case '\\':
			// tmux's q modifier prefixes special characters, including newlines.
			escaped = true
		case '\n':
			id, value, ok := strings.Cut(row.String(), "\t")
			row.Reset()
			if !ok {
				continue
			}
			if strings.HasPrefix(id, "C%") && value == tty {
				active = id[1:]
				result.Client = tty
			}
			if !strings.HasPrefix(id, "P%") || !filepath.IsAbs(value) {
				continue
			}
			if canonical, err := filepath.EvalSymlinks(value); err == nil {
				value = canonical
			}
			if id[1:] == active {
				result.Current = value
			}
			if !seen[value] {
				seen[value] = true
				result.Paths = append(result.Paths, value)
			}
		default:
			row.WriteRune(char)
		}
	}
	return result
}
