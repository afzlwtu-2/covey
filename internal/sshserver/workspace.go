package sshserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const WorkspaceExec = "covey-tmux-workspace-v1"

type workspacePeerKey struct{}

func workspaceSocket(peer string) string {
	if len(peer) != 64 || strings.Trim(peer, "0123456789abcdef") != "" {
		return ""
	}
	return "covey-" + peer[:20]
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
	socket := workspaceSocket(peer)
	if socket == "" || !WorkspaceSupported(state) {
		return nil, errors.New("tmux workspace is unavailable")
	}
	shell, home := ResolveShell(state)
	args = append([]string{"-L", socket}, args...)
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

func WorkspaceDirectories(ctx context.Context, state, peer string) WorkspacePaths {
	out, err := runWorkspace(ctx, state, peer,
		"display-message", "-p", "C#{pane_id}\t", ";",
		"list-panes", "-a", "-F", "P#{pane_id}\t#{q:pane_current_path}",
	)
	if err != nil {
		return WorkspacePaths{}
	}
	return ParseWorkspacePaths(string(out), "")
}

func WorkspaceOpenDirectory(ctx context.Context, state, peer string, directory *os.File) error {
	// tmux starts the pane in the authorized directory inode, even if a name is moved.
	path := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), directory.Fd())
	out, err := runWorkspace(ctx, state, peer, "display-message", "-p", "#{session_id}")
	session := strings.TrimSpace(string(out))
	if err != nil || session == "" {
		if _, err = runWorkspace(ctx, state, peer, "new-session", "-d", "-s", "main", "-c", path); err == nil {
			return nil
		}
		// Another connection may have created the workspace while this request started.
		session = "=main"
	}
	_, err = runWorkspace(ctx, state, peer, "new-window", "-t", session+":", "-c", path)
	return err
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
