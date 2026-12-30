//go:build !slim || terminal

package server

import (
	"context"
	"covey/internal/features"
	"covey/internal/sshserver"
	"covey/protocol"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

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

func init() {
	programParts["terminal"] = programPart{
		routes: func(s *Server, mux *http.ServeMux) {
			mux.HandleFunc("POST /v1/ssh", s.agentSSH)
		},
		features: func(ctx context.Context, s *Server, on features.Inventory) []string {
			if !on.Has("terminal") {
				return nil
			}
			if !s.agentSSHEnabled(ctx) {
				if s.DisableAgentSSH || runsAsLinuxRoot() {
					return nil
				}
				return []string{agentSSHOffFeature}
			}
			if !s.agentSSHShellReady() {
				return []string{agentSSHSetupFeature}
			}
			if on.Has("files.host") && sshserver.WorkspaceSupported(s.StateDir) {
				return []string{AgentSSHFeature, protocol.TerminalFilesFeature}
			}
			return []string{AgentSSHFeature}
		},
	}
}
