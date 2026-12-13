package client

import (
	"bufio"
	"context"
	"covey/internal/auth"
	"covey/internal/netgw"
	"covey/internal/netstats"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/protocol"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// AgentSSHError is an authenticated service rejection, not a network failure.
type AgentSSHError struct {
	Status  int
	Code    string
	Message string
}

func (e *AgentSSHError) Error() string {
	if e.Message != "" && e.Message != e.Code {
		return fmt.Sprintf("remote %d: %s (%s)", e.Status, e.Message, e.Code)
	}
	return fmt.Sprintf("remote %d: %s", e.Status, e.Code)
}

type bufferedConn struct {
	net.Conn
	r   *bufio.Reader
	end func()
}

// Close ends the session's activity too.
func (b *bufferedConn) Close() error {
	if b.end != nil {
		b.end()
	}
	return b.Conn.Close()
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// DialAgentSSH opens an mTLS-authenticated bidirectional SSH stream to a paired peer's agent.
func DialAgentSSH(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
	return dialUpgrade(ctx, id, s, p, c, "/v1/ssh", "covey-ssh", nil)
}

// DialOperateTunnel opens a raw stream to a paired device's browser (target "browser") or a
// localhost port ("port:N") under the operator grant token.
func DialOperateTunnel(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate, token, target string) (net.Conn, error) {
	return dialUpgrade(ctx, id, s, p, c, "/v1/operate/tunnel", "covey-tunnel",
		map[string]string{"X-Covey-Operator-Grant": token, "X-Covey-Tunnel": target})
}

// DialDesktop opens a remote desktop stream (covey-rd/1) to a paired peer.
// backend optionally names a capture backend, such as test-pattern-v1.
func DialDesktop(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate, backend string) (net.Conn, error) {
	headers := map[string]string{}
	if backend != "" {
		headers["X-Covey-Desktop-Backend"] = backend
	}
	return dialUpgrade(ctx, id, s, p, c, "/v1/desktop", "covey-desktop", headers)
}

// dialUpgrade performs an mTLS HTTP/1.1 upgrade to a long-lived stream.
func dialUpgrade(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate, path, upgrade string, headers map[string]string) (net.Conn, error) {
	if s == nil || id == nil || p == nil {
		return nil, errors.New("agent stream client requires identity, store, and transport")
	}
	peer, err := s.Peer(c.DeviceID)
	if err != nil || peer.Status != "paired" {
		return nil, storage.ErrDenied
	}
	raw, err := netgw.Dial(netgw.WithFeature(ctx, netgw.Feature(path)), s, c, p.Dial)
	if err != nil {
		return nil, err
	}
	tlsConn := tls.Client(raw, id.ClientTLS(c.DeviceID))
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = tlsConn.Close() })
	defer stop()

	target := url.URL{Scheme: "https", Host: c.Endpoint, Path: path}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), http.NoBody)
	if err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	req.Host = c.Endpoint
	req.Header.Set("X-Covey-Version", "1")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", upgrade)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if err := req.Write(tlsConn); err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	br := bufio.NewReader(tlsConn)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		defer res.Body.Close()
		var e protocol.Error
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&e)
		_ = tlsConn.Close()
		return nil, &AgentSSHError{Status: res.StatusCode, Code: e.Code, Message: e.Message}
	}
	if res.Header.Get("X-Covey-Version") != "1" ||
		!strings.EqualFold(strings.TrimSpace(res.Header.Get("Upgrade")), upgrade) {
		_ = res.Body.Close()
		_ = tlsConn.Close()
		return nil, errors.New("unsupported agent upgrade response")
	}
	svc := netstats.ServiceForPath(path)
	netstats.MeterOf(raw).SetService(svc)
	end := netstats.Begin(svc, netstats.DirectionOut, c.DeviceID)
	if svc == netstats.ServiceSSH && netstats.TerminalCommand() {
		endSSH, endTerminal := end, netstats.Begin(netstats.ServiceTerminal, netstats.DirectionOut, c.DeviceID)
		end = func() { endSSH(); endTerminal() }
	}
	return &bufferedConn{Conn: tlsConn, r: br, end: end}, nil
}
