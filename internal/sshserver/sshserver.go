// Package sshserver provides shared in-process SSH server session, PTY, exec, and SFTP handling.
package sshserver

import (
	"context"
	netprocess "covey/internal/netgw/process"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/netstats"
	"covey/internal/platform"
	"covey/internal/pty"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

// ResolveAppFilesDir returns the Android app files directory for a state/var
// root: the folder holding Termux's usr and home (com.termux layout).
func ResolveAppFilesDir(varRoot string) string {
	cleaned := filepath.Clean(varRoot)
	candidates := []string{
		filepath.Dir(filepath.Dir(filepath.Dir(cleaned))), // <files>/covey/tailnet/node -> <files>
		filepath.Dir(filepath.Dir(cleaned)),               // <files>/covey/tailnet -> <files>
		filepath.Dir(cleaned),                             // <files>/covey -> <files>
		cleaned,
	}
	for _, cand := range candidates {
		coveyShell := filepath.Join(cand, "usr", "bin", "covey-ssh-shell")
		if st, err := os.Stat(coveyShell); err == nil && !st.IsDir() {
			return cand
		}
	}
	return candidates[0]
}

// ResolveShell picks the interactive shell and starting directory for varRoot/stateDir.
func ResolveShell(varRoot string) (string, string) {
	if runtime.GOOS == "android" {
		appFilesDir := ResolveAppFilesDir(varRoot)
		coveyShell := filepath.Join(appFilesDir, "usr", "bin", "covey-ssh-shell")
		prefix := filepath.Dir(filepath.Dir(coveyShell))
		for _, shell := range []string{"fish", "bash"} {
			if st, err := os.Stat(filepath.Join(prefix, "bin", shell)); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
				if st, err = os.Stat(coveyShell); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
					return coveyShell, filepath.Join(appFilesDir, "home")
				}
				break
			}
		}
		return "", ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/"
	}
	if envShell := strings.TrimSpace(os.Getenv("SHELL")); envShell != "" {
		if st, err := os.Stat(envShell); err == nil && !st.IsDir() {
			return envShell, home
		}
	}
	for _, cand := range []string{"/bin/bash", "/bin/sh"} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, home
		}
	}
	return "/bin/sh", home
}

// DeviceHostKeyPath is the file holding the device's one SSH host key under Covey's state
// directory: Covey's mTLS SSH, its Tailscale SSH and its managed OpenSSH all present it.
func DeviceHostKeyPath(stateDir string) string {
	if runtime.GOOS == "android" {
		return filepath.Join(stateDir, "ssh", "covey_host_ed25519_key")
	}
	return filepath.Join(stateDir, "ssh", "ssh_host_ed25519_key")
}

// LoadOrCreateHostKeys retains the first selected key across Termux setup.
func LoadOrCreateHostKeys(varRoot string) ([]ssh.Signer, error) {
	if varRoot == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		signer, err := ssh.NewSignerFromKey(priv)
		if err != nil {
			return nil, err
		}
		return []ssh.Signer{signer}, nil
	}
	keyPath := DeviceHostKeyPath(varRoot)
	var previous []string
	if runtime.GOOS == "android" {
		home := ResolveAppFilesDir(varRoot)
		previous = []string{filepath.Join(home, "usr", "etc", "ssh", "ssh_host_ed25519_key"), filepath.Join(varRoot, "ssh", "ssh_host_ed25519_key")}
	}
	key, err := persistedHostKey(keyPath, previous...)
	if err != nil {
		return nil, err
	}
	return []ssh.Signer{key}, nil
}

func persistedHostKey(path string, previous ...string) (ssh.Signer, error) {
	raw, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return ssh.ParsePrivateKey(raw)
	}
	// Preserve the key presented by an existing installation.
	for _, candidate := range previous {
		raw, err = os.ReadFile(candidate)
		if err != nil {
			continue
		}
		if _, err = ssh.ParsePrivateKey(raw); err == nil {
			break
		}
	}
	if len(raw) == 0 || err != nil {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(priv, "")
		if err != nil {
			return nil, err
		}
		raw = pem.EncodeToMemory(block)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	temporary, err := os.CreateTemp(dir, ".ssh-host-key-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(temporary.Name())
	_, writeErr := temporary.Write(raw)
	if err := errors.Join(writeErr, temporary.Close()); err != nil {
		return nil, err
	}
	if err := linkFile(temporary.Name(), path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			// Some Android builds refuse hard links inside app storage. Create the key
			// exclusively instead, so a refused link no longer leaves the device without
			// an SSH host key.
			err = createExclusive(path, raw)
		}
		if err != nil {
			if !errors.Is(err, os.ErrExist) {
				return nil, fmt.Errorf("write SSH host key: %w", err)
			}
			raw, err = os.ReadFile(path)
			if err != nil {
				return nil, err
			}
		}
	}
	return ssh.ParsePrivateKey(raw)
}

// linkFile is a variable so tests can simulate a filesystem that refuses hard links.
var linkFile = os.Link

// createExclusive writes a new private file and fails with os.ErrExist when it is already there.
func createExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(path)
	}
	return err
}

// AllowEnvKey returns true if key matches acceptEnv patterns or is a standard safe locale/terminal variable.
func AllowEnvKey(key string, acceptEnv []string, allowSafeDefaults bool) bool {
	for _, pat := range acceptEnv {
		if matched, err := filepath.Match(pat, key); err == nil && matched {
			return true
		}
	}
	if !allowSafeDefaults {
		return false
	}
	if slices.Contains([]string{"TERM", "LANG", "COLORTERM"}, key) {
		return true
	}
	return strings.HasPrefix(key, "LC_") && !strings.ContainsRune(key, '=')
}

func resolveSFTPServer() string {
	for _, cand := range []string{
		"/usr/lib/ssh/sftp-server",
		"/usr/libexec/sftp-server",
		"/usr/libexec/openssh/sftp-server",
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func buildCommand(ctx context.Context, shellPath, origCmd string) *exec.Cmd {
	base := filepath.Base(shellPath)
	if base == "covey-ssh-shell" {
		return exec.CommandContext(ctx, shellPath)
	}
	if origCmd == "internal-sftp" {
		if sftpBin := resolveSFTPServer(); sftpBin != "" {
			return exec.CommandContext(ctx, sftpBin)
		}
	}
	if origCmd != "" {
		return exec.CommandContext(ctx, shellPath, "-c", origCmd)
	}
	return exec.CommandContext(ctx, shellPath, "-l")
}

type activityPeerKey struct{}
type networkStateKey struct{}

// WithNetworkState applies the receiving Covey device's policy to commands it launches.
func WithNetworkState(ctx context.Context, state string) context.Context {
	return context.WithValue(ctx, networkStateKey{}, state)
}

// WithPeer names the device behind a session, for Home's activity dots.
func WithPeer(ctx context.Context, peer string) context.Context {
	return context.WithValue(ctx, activityPeerKey{}, peer)
}

func sessionPeer(ctx context.Context) string {
	if p, _ := ctx.Value(activityPeerKey{}).(string); p != "" {
		return p
	}
	p, _ := ctx.Value(workspacePeerKey{}).(string)
	return p
}

// sessionService tells a terminal session or command apart from a file copy (SFTP, scp,
// rsync), which counts as file transfers.
func sessionService(cmd string) string {
	if cmd == "internal-sftp" {
		return netstats.ServiceFiles
	}
	fields := strings.Fields(cmd)
	if len(fields) > 0 {
		switch filepath.Base(fields[0]) {
		case "scp", "rsync", "sftp-server":
			return netstats.ServiceFiles
		}
	}
	return netstats.ServiceTerminal
}

// ServeSessionChannel handles an accepted SSH "session" channel with PTY, resize, env, shell, exec, and SFTP.
func ServeSessionChannel(
	ctx context.Context,
	ch ssh.Channel,
	in <-chan *ssh.Request,
	shellPath, homeDir string,
	acceptEnv []string,
	allowSafeDefaults bool,
) {
	defer ch.Close()
	var ptyMaster *os.File
	hasPTY := false
	cols, rows := 80, 24
	termEnv := "xterm-256color"
	extraEnv := []string{}
	started := false
	endActivity := func() {}
	defer func() { endActivity() }()
	var homeGuard *os.File
	defer func() {
		if homeGuard != nil {
			_ = homeGuard.Close()
		}
	}()

	startSession := func(origCmd string) bool {
		if started {
			return false
		}
		started = true
		if shellPath == "" {
			_, _ = io.WriteString(ch.Stderr(), "On this device, open Networks → SSH and choose Set up Terminal.\r\n")
			return false
		}
		endActivity = netstats.Begin(sessionService(origCmd), netstats.DirectionIn, sessionPeer(ctx))
		if origCmd == WorkspaceExec {
			peer, _ := ctx.Value(workspacePeerKey{}).(string)
			if !validWorkspacePeer(peer) || !hasPTY {
				return false
			}
			attach, err := workspaceAttachCommand(ctx, shellPath, homeDir, peer)
			if err != nil {
				_, _ = io.WriteString(ch.Stderr(), err.Error()+"\r\n")
				return false
			}
			origCmd = attach
		}
		if runtime.GOOS == "android" {
			var err error
			homeGuard, err = platform.LockTermuxHome(homeDir, false)
			if err != nil {
				_, _ = io.WriteString(ch.Stderr(), "Terminal Home is busy. Try again after restore.\r\n")
				return false
			}
		}
		cmd := buildCommand(ctx, shellPath, origCmd)
		state, _ := ctx.Value(networkStateKey{}).(string)
		program, args, err := netprocess.ProcessCommand(state, cmd.Path, cmd.Args[1:])
		if err != nil {
			_, _ = io.WriteString(ch.Stderr(), err.Error()+"\r\n")
			return false
		}
		cmd = exec.CommandContext(ctx, program, args...)
		cmd.Dir = homeDir
		env := append(os.Environ(), "TERM="+termEnv)
		env = append(env, extraEnv...)
		if origCmd != "" || filepath.Base(shellPath) == "covey-ssh-shell" {
			env = append(env, "SSH_ORIGINAL_COMMAND="+origCmd)
		}
		cmd.Env = netprocess.SetProcessProxyEnv(env, netprocess.ProcessProxyAddress(state))
		if hasPTY {
			master, slave, pErr := pty.Open(cols, rows)
			if pErr != nil {
				return false
			}
			ptyMaster = master
			cmd.Stdin = slave
			cmd.Stdout = slave
			cmd.Stderr = slave
			cmd.SysProcAttr = &syscall.SysProcAttr{
				Setsid:  true,
				Setctty: true,
				Ctty:    0,
			}
			if sErr := cmd.Start(); sErr != nil {
				_ = slave.Close()
				_ = master.Close()
				return false
			}
			_ = slave.Close()
			go func() {
				_, _ = io.Copy(master, ch)
				_ = master.Close()
			}()
			go func() {
				_, _ = io.Copy(ch, master)
			}()
			go func() {
				waitErr := cmd.Wait()
				code := uint32(0)
				if waitErr != nil {
					var exitErr *exec.ExitError
					if errors.As(waitErr, &exitErr) {
						code = uint32(exitErr.ExitCode())
					} else {
						code = 1
					}
				}
				_ = master.Close()
				var status [4]byte
				binary.BigEndian.PutUint32(status[:], code)
				_, _ = ch.SendRequest("exit-status", false, status[:])
				_ = ch.CloseWrite()
				_ = ch.Close()
			}()
			return true
		}

		stdin, errIn := cmd.StdinPipe()
		stdout, errOut := cmd.StdoutPipe()
		stderr, errErr := cmd.StderrPipe()
		if errIn != nil || errOut != nil || errErr != nil || cmd.Start() != nil {
			return false
		}
		go func() {
			_, _ = io.Copy(stdin, ch)
			_ = stdin.Close()
		}()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = io.Copy(ch, stdout) }()
		go func() { defer wg.Done(); _, _ = io.Copy(ch.Stderr(), stderr) }()
		go func() {
			wg.Wait()
			waitErr := cmd.Wait()
			code := uint32(0)
			if waitErr != nil {
				var exitErr *exec.ExitError
				if errors.As(waitErr, &exitErr) {
					code = uint32(exitErr.ExitCode())
				} else {
					code = 1
				}
			}
			var status [4]byte
			binary.BigEndian.PutUint32(status[:], code)
			_, _ = ch.SendRequest("exit-status", false, status[:])
			_ = ch.CloseWrite()
			_ = ch.Close()
		}()
		return true
	}

	for req := range in {
		ok := false
		switch req.Type {
		case "pty-req":
			if len(req.Payload) >= 4 {
				tLen := int(binary.BigEndian.Uint32(req.Payload[:4]))
				if len(req.Payload) >= 4+tLen+8 {
					termEnv = string(req.Payload[4 : 4+tLen])
					cols = int(binary.BigEndian.Uint32(req.Payload[4+tLen : 8+tLen]))
					rows = int(binary.BigEndian.Uint32(req.Payload[8+tLen : 12+tLen]))
				}
			}
			hasPTY = true
			ok = true
		case "window-change":
			if len(req.Payload) >= 8 {
				w := int(binary.BigEndian.Uint32(req.Payload[:4]))
				h := int(binary.BigEndian.Uint32(req.Payload[4:8]))
				cols, rows = w, h
				if ptyMaster != nil {
					_ = pty.SetSize(ptyMaster, w, h)
				}
			}
			ok = true
		case "env":
			if len(req.Payload) >= 4 {
				kLen := int(binary.BigEndian.Uint32(req.Payload[:4]))
				if len(req.Payload) >= 8+kLen {
					key := string(req.Payload[4 : 4+kLen])
					vLen := int(binary.BigEndian.Uint32(req.Payload[4+kLen : 8+kLen]))
					if len(req.Payload) >= 8+kLen+vLen {
						val := string(req.Payload[8+kLen : 8+kLen+vLen])
						if AllowEnvKey(key, acceptEnv, allowSafeDefaults) {
							extraEnv = append(extraEnv, key+"="+val)
							ok = true
						}
					}
				}
			}
		case "shell":
			ok = startSession("")
		case "exec":
			cmdStr := ""
			if len(req.Payload) >= 4 {
				cLen := int(binary.BigEndian.Uint32(req.Payload[:4]))
				if len(req.Payload) >= 4+cLen {
					cmdStr = string(req.Payload[4 : 4+cLen])
				}
			}
			ok = startSession(cmdStr)
		case "subsystem":
			sub := ""
			if len(req.Payload) >= 4 {
				sLen := int(binary.BigEndian.Uint32(req.Payload[:4]))
				if len(req.Payload) >= 4+sLen {
					sub = string(req.Payload[4 : 4+sLen])
				}
			}
			if sub == "sftp" {
				ok = startSession("internal-sftp")
			}
		}
		if req.WantReply {
			_ = req.Reply(ok, nil)
		}
	}
	if ptyMaster != nil {
		_ = ptyMaster.Close()
	}
}

// HandleMTLSConn runs an SSH server directly over an already-mTLS-authenticated connection.
// Callers MUST verify the TLS client certificate and peer pairing status before calling this function.
func HandleMTLSConn(ctx context.Context, nc net.Conn, varRoot string, peerID string) error {
	defer nc.Close()
	signers, err := LoadOrCreateHostKeys(varRoot)
	if err != nil || len(signers) == 0 {
		return fmt.Errorf("agent ssh: host keys unavailable: %w", err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-Covey-mTLS",
		NoClientAuth:  true,
		NoClientAuthCallback: func(ssh.ConnMetadata) (*ssh.Permissions, error) {
			return &ssh.Permissions{Extensions: map[string]string{"peer_id": peerID}}, nil
		},
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return &ssh.Permissions{Extensions: map[string]string{"peer_id": peerID}}, nil
		},
	}
	for _, signer := range signers {
		cfg.AddHostKey(signer)
	}
	sconn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return nil
	}
	defer sconn.Close()
	sessCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-sessCtx.Done()
		_ = sconn.Close()
	}()
	go ssh.DiscardRequests(reqs)

	shellPath, homeDir := ResolveShell(varRoot)
	for newChan := range chans {
		if newChan.ChannelType() == "direct-tcpip" {
			go forwardLoopback(sessCtx, newChan)
			continue
		}
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		ctx := WithNetworkState(context.WithValue(sessCtx, workspacePeerKey{}, peerID), varRoot)
		go ServeSessionChannel(ctx, ch, requests, shellPath, homeDir, nil, true)
	}
	return nil
}

// forwardLoopback serves an SSH "direct-tcpip" channel to a port on this device's own loopback
// (a dev server an agent started, for example), so a paired device can view it. Only loopback
// destinations are allowed: a peer with SSH access can already reach those through a shell,
// while other hosts would turn the device into a proxy into its network.
func forwardLoopback(ctx context.Context, newChan ssh.NewChannel) {
	var req struct {
		Host     string
		Port     uint32
		OrigHost string
		OrigPort uint32
	}
	if err := ssh.Unmarshal(newChan.ExtraData(), &req); err != nil || req.Port == 0 || req.Port > 65535 {
		_ = newChan.Reject(ssh.ConnectionFailed, "bad forward request")
		return
	}
	host := strings.Trim(req.Host, "[]")
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		_ = newChan.Reject(ssh.Prohibited, "only this device's loopback ports can be forwarded")
		return
	}
	var d gwsocket.Dialer
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	target, err := d.DialContext(dctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(int(req.Port))))
	cancel()
	if err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newChan.Accept()
	if err != nil {
		_ = target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(target, ch); closeWrite(target); done <- struct{}{} }()
	go func() { _, _ = io.Copy(ch, target); _ = ch.CloseWrite(); done <- struct{}{} }()
	select {
	case <-done:
		<-done
	case <-ctx.Done():
	}
	_ = ch.Close()
	_ = target.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
