package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/platform"
	"covey/internal/sshserver"
)

// OpenAndroidTerminalDirectory opens a new window in the local Termux workspace.
// The caller resolves the path through Android's local Files provider first.
func OpenAndroidTerminalDirectory(ctx context.Context, stateDir, directory, client string) error {
	lock, err := platform.LockTermuxHome(termuxBackupHome(stateDir), false)
	if err != nil {
		return err
	}
	defer lock.Close()
	canonical, err := filepath.EvalSymlinks(directory)
	if err != nil || !filepath.IsAbs(directory) || canonical != directory {
		return errors.New("choose a local directory without symlinks")
	}
	if entry, err := os.Stat(directory); err != nil || !entry.IsDir() {
		return errors.New("the directory is no longer available")
	}
	tmux, config, home, env, err := PrepareLocalTerminalEnvironment(stateDir, "")
	if err != nil {
		return err
	}
	if filepath.Base(tmux) != "tmux" {
		return ErrTmuxUnavailable
	}
	// tmux expands formats in -c, including in filenames passed as one argument.
	path := strings.ReplaceAll(directory, "#", "##")
	command := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, tmux, append(append([]string{}, config[:2]...), args...)...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = home, env, time.Second
		return cmd.CombinedOutput()
	}
	session := "=main"
	if strings.HasPrefix(client, "/dev/pts/") {
		if out, err := command("list-clients", "-F", "#{client_tty}\t#{session_id}"); err == nil {
			for _, row := range strings.Split(string(out), "\n") {
				if tty, id, ok := strings.Cut(row, "\t"); ok && tty == client && strings.HasPrefix(id, "$") {
					session = id
					break
				}
			}
		}
	}
	if session == "=main" {
		if _, err := command("has-session", "-t", session); err != nil {
			if out, err := command("new-session", "-d", "-s", "main", "-c", path); err == nil {
				return nil
			} else if _, probe := command("has-session", "-t", session); probe != nil {
				return fmt.Errorf("start Termux in the folder: %w: %s", err, strings.TrimSpace(string(out)))
			}
		}
	}
	if out, err := command("new-window", "-t", session+":", "-c", path); err != nil {
		return fmt.Errorf("open Termux window: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

type terminalDirectories = sshserver.WorkspacePaths

func tmuxPaneDirectories(ctx context.Context, executable string, config []string, home string, env []string, tty string) terminalDirectories {
	ctx, cancel := context.WithTimeout(ctx, tmuxProbeTimeout)
	defer cancel()
	args := append([]string{}, config...)
	args = append(args,
		"list-clients", "-F", "C#{pane_id}\t#{client_tty}", ";",
		"list-panes", "-a", "-F", "P#{pane_id}\t#{q:pane_current_path}",
	)
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = home, env, time.Second
	out, err := cmd.Output()
	if err != nil {
		return terminalDirectories{}
	}
	return sshserver.ParseWorkspacePaths(string(out), tty)
}
