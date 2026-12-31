//go:build !slim || terminal || agents || mcp

// Commands and terminals on a paired device over its agent SSH stream.
package main

import (
	"bufio"
	"bytes"
	"context"
	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/storage"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
)

func runAgentSSHCommand(
	ctx context.Context,
	store *storage.Store,
	id *auth.Identity,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	req agentSSHRunRequest,
	onChunk func(stream, chunk string),
) (bootstrap.ExecResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return bootstrap.ExecResult{}, errors.New("command required")
	}
	conn, ep, err := dialAgentSSHStream(
		ctx, store, id, req.PeerID,
		stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal, wgTunnelOnly,
		req.Transport, req.Endpoint,
	)
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	sshClient, err := bootstrap.NewAgentSSHClient(ctx, conn, ep)
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	defer sshClient.Close()

	sess, err := sshClient.NewSession()
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	defer sess.Close()

	stdoutPipe, err := sess.StdoutPipe()
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	stderrPipe, err := sess.StderrPipe()
	if err != nil {
		return bootstrap.ExecResult{}, err
	}
	if err = sess.Start(req.Command); err != nil {
		return bootstrap.ExecResult{}, err
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	var cbMu sync.Mutex
	var readersWG sync.WaitGroup
	readPipe := func(streamName string, r io.Reader, dst *bytes.Buffer) {
		defer readersWG.Done()
		buf := make([]byte, 4096)
		for {
			n, rerr := r.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				dst.WriteString(chunk)
				if onChunk != nil {
					cbMu.Lock()
					onChunk(streamName, chunk)
					cbMu.Unlock()
				}
			}
			if rerr != nil {
				return
			}
		}
	}
	readersWG.Add(2)
	go readPipe("stdout", stdoutPipe, &stdoutBuf)
	go readPipe("stderr", stderrPipe, &stderrBuf)
	readersWG.Wait()
	waitErr := sess.Wait()
	exitCode := 0
	if waitErr != nil {
		var exitErr interface{ ExitStatus() int }
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitStatus()
		} else {
			return bootstrap.ExecResult{
				Host:     ep,
				Stdout:   stdoutBuf.String(),
				Stderr:   stderrBuf.String(),
				ExitCode: -1,
			}, waitErr
		}
	}
	return bootstrap.ExecResult{
		Host:     ep,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: exitCode,
	}, nil
}

func runAgentTerminalSession(
	ctx context.Context,
	store *storage.Store,
	id *auth.Identity,
	stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal string,
	wgTunnelOnly bool,
	req agentTerminalRequest,
	frames *bufio.Scanner,
) error {
	peer, err := store.Peer(req.PeerID)
	if err != nil || peer.Status != "paired" {
		return storage.ErrDenied
	}
	conn, ep, err := dialAgentSSHStream(
		ctx, store, id, peer.ID,
		stateDir, ifaceName, cidrVal, controlSock, tailnetModeVal, wgBackendVal, wgTunnelOnly,
		req.Transport, req.Endpoint,
	)
	if err != nil {
		return err
	}
	sshClient, err := bootstrap.NewAgentSSHClient(ctx, conn, ep)
	if err != nil {
		return err
	}
	defer sshClient.Close()
	return bootstrap.StreamSSHClientTerminal(ctx, sshClient, req.Columns, req.Rows, frames, os.Stdout, nil)
}
