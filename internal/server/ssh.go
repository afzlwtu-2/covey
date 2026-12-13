package server

import (
	"bufio"
	"context"
	"covey/internal/sshserver"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

const AgentSSHFeature = "agent-ssh-v1"
const agentSSHSetupFeature = "agent-ssh-terminal-setup-v1"

// agentSSHOffFeature tells a paired device that the owner switched Agent SSH off here, so its
// Terminal button can say where to turn it on instead of only being greyed out.
const agentSSHOffFeature = "agent-ssh-off-v1"

type hijackedSSHConn struct {
	net.Conn
	r  *bufio.Reader
	rx *atomic.Int64
	tx *atomic.Int64
}

func (c *hijackedSSHConn) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.rx != nil {
		c.rx.Add(int64(n))
	}
	return n, err
}

func (c *hijackedSSHConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 && c.tx != nil {
		c.tx.Add(int64(n))
	}
	return n, err
}

func (s *Server) agentSSHEnabled(ctx context.Context) bool {
	if s.DisableAgentSSH || (runtime.GOOS == "linux" && os.Geteuid() == 0) {
		return false
	}
	policy, err := s.Store.NetworkPolicy(ctx, nil)
	return err == nil && policy["network_agent_ssh"]
}

func (s *Server) agentSSHShellReady() bool {
	if runtime.GOOS != "android" {
		return true
	}
	shell, _ := sshserver.ResolveShell(s.StateDir)
	return shell != ""
}

func (s *Server) agentSSH(w http.ResponseWriter, r *http.Request) {
	if !s.agentSSHEnabled(r.Context()) {
		fail(w, http.StatusNotFound, "agent_ssh_disabled")
		return
	}
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if !s.agentSSHShellReady() {
		fail(w, http.StatusServiceUnavailable, "terminal_setup_required")
		return
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "covey-ssh") {
		fail(w, http.StatusUpgradeRequired, "upgrade_required")
		return
	}
	access, err := s.Store.AgentSSHAccess(r.Context(), peerID(r), "request")
	if err != nil || !access.Allowed {
		fail(w, http.StatusForbidden, "ssh_approval_required")
		return
	}
	// Load the host key before switching protocols: once the 101 is sent a failure can only
	// close the stream, and the client sees an SSH connection that closes with no reason.
	if _, err := sshserver.LoadOrCreateHostKeys(s.StateDir); err != nil {
		failMessage(w, http.StatusInternalServerError, "ssh_host_key_unavailable", "this device could not load its SSH host key: "+err.Error())
		return
	}
	rc := http.NewResponseController(w)
	conn, rw, err := rc.Hijack()
	if err != nil {
		fail(w, http.StatusInternalServerError, "hijack_failed")
		return
	}
	defer conn.Close()
	defer HoldSession()()
	// Hijacked sessions are outside http.Server shutdown. Recheck both policy and
	// pairing so disabling SSH or revoking a peer terminates existing sessions
	// within a second, without a database query per session every 500 ms.
	sessionCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				_ = conn.Close()
				return
			case <-ticker.C:
				access, err := s.Store.AgentSSHAccess(sessionCtx, peerID(r), "")
				if !s.agentSSHEnabled(sessionCtx) || err != nil || !access.Allowed {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	_ = conn.SetDeadline(time.Time{})

	if _, err := io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: covey-ssh\r\nX-Covey-Version: 1\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	var rx, tx *atomic.Int64
	if s.Stats != nil {
		s.Stats.ActiveSSH.Add(1)
		defer s.Stats.ActiveSSH.Add(-1)
		rx = &s.Stats.BytesReceived
		tx = &s.Stats.BytesSent
	}
	wrapped := &hijackedSSHConn{Conn: conn, r: rw.Reader, rx: rx, tx: tx}
	_ = sshserver.HandleMTLSConn(sessionCtx, wrapped, s.StateDir, peerID(r))
}

// sshHostKey is this device's SSH host key in authorized_keys form, read once (every Covey SSH
// server presents it); empty when no state directory holds one.
func (s *Server) sshHostKey() string {
	s.hostKeyOnce.Do(func() {
		if s.StateDir == "" {
			return
		}
		signers, err := sshserver.LoadOrCreateHostKeys(s.StateDir)
		if err != nil || len(signers) == 0 {
			return
		}
		s.hostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signers[0].PublicKey())))
	})
	return s.hostKey
}
