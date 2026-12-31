//go:build !slim || terminal || agents || mcp

// `covey-core port-forward PEER PORT`: serves a paired device's loopback port (a dev server an agent started there) on a local loopback port over Covey's agent SSH, so a link like http://localhost:8080 in a remote chat opens in this device's browser.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"covey/internal/bootstrap"

	"golang.org/x/crypto/ssh"
)

// portForwardDial opens an authenticated agent SSH stream to the peer.
type portForwardDial func(ctx context.Context) (net.Conn, error)

// portForwarder keeps one SSH client to the peer and opens a forward per local connection,
// dialling again when the link dropped.
type portForwarder struct {
	dial   portForwardDial
	remote string
	mu     sync.Mutex
	client *ssh.Client
}

func (f *portForwarder) sshClient(ctx context.Context) (*ssh.Client, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client != nil {
		return f.client, nil
	}
	conn, err := f.dial(ctx)
	if err != nil {
		return nil, err
	}
	c, err := bootstrap.NewAgentSSHClient(ctx, conn, "covey-agent")
	if err != nil {
		return nil, err
	}
	f.client = c
	go func() {
		_ = c.Wait()
		f.mu.Lock()
		if f.client == c {
			f.client = nil
		}
		f.mu.Unlock()
	}()
	return c, nil
}

func (f *portForwarder) serve(ctx context.Context, local net.Conn) {
	defer local.Close()
	var remote net.Conn
	for attempt := 0; attempt < 2; attempt++ {
		c, err := f.sshClient(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "port-forward:", err)
			return
		}
		remote, err = c.Dial("tcp", f.remote)
		if err == nil {
			break
		}
		var open *ssh.OpenChannelError
		if errors.As(err, &open) {
			fmt.Fprintln(os.Stderr, "port-forward:", err)
			return // refused by the peer: nothing listens there, or not allowed
		}
		// The SSH link went away: drop it and dial once more.
		f.mu.Lock()
		if f.client == c {
			f.client = nil
		}
		f.mu.Unlock()
		_ = c.Close()
	}
	if remote == nil {
		return
	}
	defer remote.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, local); done <- struct{}{} }()
	go func() { _, _ = io.Copy(local, remote); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// portForwardCommand listens on 127.0.0.1 (an ephemeral port), prints {"port":N} once ready
// and forwards each connection until stdin closes (the app that started it went away).
func portForwardCommand(ctx context.Context, dial portForwardDial, portArg string, stdin io.Reader, stdout io.Writer) error {
	port, err := strconv.Atoi(portArg)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("port-forward PEER PORT (1-65535)")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	f := &portForwarder{dial: dial, remote: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	// Connect first so a peer that refuses SSH fails here, not on the browser's first request.
	dctx, dcancel := context.WithTimeout(ctx, 45*time.Second)
	_, err = f.sshClient(dctx)
	dcancel()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := json.NewEncoder(stdout).Encode(map[string]int{"port": ln.Addr().(*net.TCPAddr).Port, "remote_port": port}); err != nil {
		return err
	}
	go func() {
		_, _ = io.Copy(io.Discard, stdin)
		cancel()
	}()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		f.mu.Lock()
		if f.client != nil {
			_ = f.client.Close()
		}
		f.mu.Unlock()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go f.serve(ctx, c)
	}
}
