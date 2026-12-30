package bootstrap

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/selfexe"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"covey/internal/storage"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Send credentials once over a private socket. Only the socket path reaches
// tmux's process arguments, and the request is never written to disk.
func savedTerminalCommand(ctx context.Context, state, home string, env []string, target RemoteTerminalTarget) (string, []string, error) {
	cli, args, delivered, cleanup, err := prepareSavedTerminal(state, target)
	if err != nil {
		return "", nil, err
	}
	if runtime.GOOS != "android" {
		if _, err := exec.LookPath("tmux"); err != nil {
			return cli, args, nil
		}
	}
	program, tmuxArgs, err := tmuxRemoteWindow(ctx, home, env, target.Name, cli, args, runSSHInPane)
	if err == nil && program != cli {
		err = waitSavedTerminal(ctx, delivered)
	}
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("start SSH tab: %w", err)
	}
	return program, tmuxArgs, nil
}

func waitSavedTerminal(ctx context.Context, delivered <-chan error) error {
	select {
	case err := <-delivered:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// prepareSavedTerminal starts the one-shot credential socket and returns the ssh-tab command
// that reads it. The socket closes after one delivery or 15 seconds.
func prepareSavedTerminal(state string, target RemoteTerminalTarget) (string, []string, <-chan error, func(), error) {
	cli, err := selfexe.Path()
	if err != nil {
		return "", nil, nil, nil, err
	}
	dir, err := os.MkdirTemp(state, "ssh-")
	if err != nil {
		return "", nil, nil, nil, err
	}
	socket := filepath.Join(dir, "in")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		_ = os.Remove(dir)
		return "", nil, nil, nil, err
	}
	cleanup := func() {
		_ = listener.Close()
		_ = os.Remove(dir)
	}
	delivered := make(chan error, 1)
	go func() {
		defer cleanup()
		_ = listener.SetDeadline(time.Now().Add(15 * time.Second))
		conn, err := listener.AcceptUnix()
		if err == nil {
			_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			err = json.NewEncoder(conn).Encode(target)
			_ = conn.Close()
		}
		delivered <- err
	}()

	args := []string{"--state", state, "ssh-tab", socket}
	if runtime.GOOS == "android" {
		// Use Bionic to load the native CLI even inside the Termux environment.
		args = append([]string{"-c", androidNativeShellCommand, "covey", cli}, args...)
		cli = "/system/bin/sh"
	}
	return cli, args, delivered, cleanup, nil
}

// RunSSHTab runs inside a tmux pane, with its own PTY and no Flutter dependency.
func RunSSHTab(ctx context.Context, opts TailnetOptions, store *storage.Store, socket string) error {
	dir := filepath.Dir(socket)
	if filepath.Dir(dir) != filepath.Clean(opts.StateDir) || filepath.Base(socket) != "in" {
		return errors.New("invalid SSH tab socket")
	}
	conn, err := (&gwsocket.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var target RemoteTerminalTarget
	err = json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&target)
	_ = conn.Close()
	if err != nil {
		return err
	}
	if target.GuestSession != "" {
		request := TerminalRequest{ID: target.GuestSession, GuestCredentials: target.GuestCredentials}
		if err := store.SetGuestTerminal(ctx, request.ID, "approve", ""); err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = store.RevokeGuest(cleanup, request.ID)
		}()
		return withGuestSSH(ctx, opts, store, request, attachSSHTab)
	}

	host, err := store.SSHHost(ctx, target.SSHHost)
	if err != nil {
		return err
	}
	opts.SSHTransport = host.Transport
	client, _, _, _, err := dialSSHParams(ctx, opts, host.Host, host.Port, host.User,
		target.Password, target.PrivateKeyPEM, target.KeyPassphrase, host.Fingerprint)
	if err != nil {
		return err
	}
	defer client.Close()
	return attachSSHTab(ctx, client, nil)
}

func attachSSHTab(ctx context.Context, client *ssh.Client, check func() error) error {
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	setup, cancelSetup := context.WithTimeout(ctx, 15*time.Second)
	defer cancelSetup()
	stopSetup := context.AfterFunc(setup, func() { _ = client.Close() })
	defer stopSetup()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)

	size := func() (int, int) {
		if ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err == nil {
			return terminalSize(int(ws.Col), int(ws.Row))
		}
		return 80, 24
	}
	cols, rows := size()
	session.Stdin, session.Stdout, session.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := session.RequestPty("xterm-256color", rows, cols, nil); err != nil {
		return err
	}
	if err := session.Shell(); err != nil {
		return err
	}
	stopSetup()
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	defer signal.Stop(resize)
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	var ticks <-chan time.Time
	if check != nil {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case <-resize:
			cols, rows := size()
			if err := session.WindowChange(rows, cols); err != nil {
				return err
			}
		case <-ticks:
			if err := check(); err != nil {
				return err
			}
		}
	}
}
