// Operator grants on the operating device (`/v1/operate…`): a device running a chat that this device operates presents the token it was given, and may then reach this device's browser over CDP, its localhost ports, and expose its own ports here, within the scopes the owner allows.
package server

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"covey/internal/opgrant"
)

// TunnelHeader names what a tunnel reaches: "browser" or "port:N".
const TunnelHeader = "X-Covey-Tunnel"

// ExposedPort is a port of a chat device served on this device's localhost.
type ExposedPort struct {
	Peer       string `json:"peer"`
	Port       int    `json:"port"`        // on this device
	RemotePort int    `json:"remote_port"` // on the peer
	Until      int64  `json:"until"`       // Unix ms
}

// OperateHooks connect the operate routes to the agent.
type OperateHooks struct {
	Grants *opgrant.Store
	// Browser is the address of this device's browser CDP endpoint, starting one when needed;
	// opts is the tunnel target's query (accounts, visible, browser, profile).
	Browser func(ctx context.Context, opts url.Values) (string, error)
	// Profiles lists the signed-in browser profiles here (for the accounts scope).
	Profiles func() any
	// BrowserDone runs when a browser tunnel with these options ends (Firefox write-back).
	BrowserDone func(opts url.Values)
	// Expose serves peer's 127.0.0.1:remotePort on this device's 127.0.0.1:port (another free
	// port when that one is taken) until the time given, and returns the port used.
	Expose func(ctx context.Context, peer string, port, remotePort int, until time.Time) (int, error)
	// Exposed lists peer's ports served here; Unexpose stops one (0: all of them).
	Exposed  func(peer string) []ExposedPort
	Unexpose func(peer string, port int) error
}

func (s *Server) operateGrant(w http.ResponseWriter, r *http.Request, scope string) (opgrant.Grant, bool) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return opgrant.Grant{}, false
	}
	if s.Operate == nil || s.Operate.Grants == nil {
		fail(w, http.StatusNotFound, "operate_unavailable")
		return opgrant.Grant{}, false
	}
	g, err := s.Operate.Grants.Check(r.Header.Get(opgrant.Header), peerID(r), scope)
	switch {
	case errors.Is(err, opgrant.ErrScope):
		failMessage(w, http.StatusForbidden, "operator_scope_off", "The owner does not let agents use this device's "+scope+
			" (Agents → settings → Agents I operate on other devices).")
		return g, false
	case err != nil:
		failMessage(w, http.StatusForbidden, "operator_grant_required", err.Error())
		return g, false
	}
	return g, true
}

// operatorAllows reports whether the request carries a live operator grant with scope.
func (s *Server) operatorAllows(r *http.Request, scope string) bool {
	if s.Operate == nil || s.Operate.Grants == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return false
	}
	_, err := s.Operate.Grants.Check(r.Header.Get(opgrant.Header), peerID(r), scope)
	return err == nil
}

// operateInfo reports the grant and the ports exposed here.
func (s *Server) operateInfo(w http.ResponseWriter, r *http.Request) {
	g, ok := s.operateGrant(w, r, "")
	if !ok {
		return
	}
	out := map[string]any{"scopes": g.Scopes, "expires": g.Expires, "exposed": []ExposedPort{}}
	if s.Operate.Exposed != nil {
		out["exposed"] = s.Operate.Exposed(peerID(r))
	}
	if g.Allows(opgrant.ScopeAccounts) && s.Operate.Profiles != nil {
		out["browser_profiles"] = s.Operate.Profiles()
	}
	send(w, http.StatusOK, out)
}

// operateExpose serves the chat device's port here, or stops it ({"port":N,"close":true}).
func (s *Server) operateExpose(w http.ResponseWriter, r *http.Request) {
	g, ok := s.operateGrant(w, r, opgrant.ScopePorts)
	if !ok {
		return
	}
	var req struct {
		Port       int  `json:"port"`
		RemotePort int  `json:"remote_port"`
		Close      bool `json:"close"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "invalid_expose")
		return
	}
	if req.Close {
		if s.Operate.Unexpose == nil {
			fail(w, http.StatusNotFound, "operate_unavailable")
			return
		}
		if err := s.Operate.Unexpose(peerID(r), req.Port); err != nil {
			failMessage(w, http.StatusBadRequest, "expose_failed", err.Error())
			return
		}
		send(w, http.StatusOK, map[string]any{"closed": req.Port})
		return
	}
	if req.RemotePort == 0 {
		req.RemotePort = req.Port
	}
	if req.RemotePort < 1 || req.RemotePort > 65535 || req.Port < 0 || req.Port > 65535 || s.Operate.Expose == nil {
		fail(w, http.StatusBadRequest, "invalid_expose")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	port, err := s.Operate.Expose(ctx, peerID(r), req.Port, req.RemotePort, time.UnixMilli(g.Expires))
	if err != nil {
		failMessage(w, http.StatusBadGateway, "expose_failed", err.Error())
		return
	}
	send(w, http.StatusOK, ExposedPort{Peer: peerID(r), Port: port, RemotePort: req.RemotePort, Until: g.Expires})
}

// operateTunnel turns the request into a raw stream to this device's browser (CDP) or a
// localhost port, for as long as the grant allows it.
func (s *Server) operateTunnel(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "covey-tunnel") {
		fail(w, http.StatusUpgradeRequired, "upgrade_required")
		return
	}
	target := strings.TrimSpace(r.Header.Get(TunnelHeader))
	scope := opgrant.ScopePorts
	// "browser", or "browser?accounts=1&visible=1&browser=edge&profile=Default".
	name, rawOpts, _ := strings.Cut(target, "?")
	opts, _ := url.ParseQuery(rawOpts)
	if name == "browser" {
		scope = opgrant.ScopeBrowser
		target = "browser"
	}
	g, ok := s.operateGrant(w, r, scope)
	if !ok {
		return
	}
	if target == "browser" && opts.Get("accounts") == "1" && !g.Allows(opgrant.ScopeAccounts) {
		failMessage(w, http.StatusForbidden, "operator_scope_off", "The owner does not let agents use this device's signed-in browser profile "+
			"(Agents → settings → Chats I operate on other devices → Signed-in browser).")
		return
	}
	var addr string
	switch {
	case target == "browser":
		if s.Operate.Browser == nil {
			fail(w, http.StatusNotFound, "browser_unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		a, err := s.Operate.Browser(ctx, opts)
		cancel()
		if err != nil {
			failMessage(w, http.StatusServiceUnavailable, "browser_unavailable", err.Error())
			return
		}
		addr = a
		if done := s.Operate.BrowserDone; done != nil {
			defer done(opts)
		}
	case strings.HasPrefix(target, "port:"):
		n, err := strconv.Atoi(strings.TrimPrefix(target, "port:"))
		if err != nil || n < 1 || n > 65535 {
			fail(w, http.StatusBadRequest, "invalid_tunnel")
			return
		}
		addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(n))
	default:
		fail(w, http.StatusBadRequest, "invalid_tunnel")
		return
	}
	upstream, err := gwsocket.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		failMessage(w, http.StatusBadGateway, "tunnel_target_unreachable", "Nothing answers on "+addr+" on this device.")
		return
	}
	defer upstream.Close()
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		fail(w, http.StatusInternalServerError, "hijack_failed")
		return
	}
	defer conn.Close()
	defer HoldSession()()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	token, peer := r.Header.Get(opgrant.Header), peerID(r)
	go func() {
		// Hijacked streams are outside the server's shutdown: end them when the grant ends.
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if _, err := s.Operate.Grants.Check(token, peer, scope); err != nil || !s.paired(r) {
					_ = conn.Close()
					_ = upstream.Close()
					return
				}
			}
		}
	}()
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: covey-tunnel\r\nX-Covey-Version: 1\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
	in := &hijackedSSHConn{Conn: conn, r: rw.Reader}
	if s.Stats != nil {
		in.rx, in.tx = &s.Stats.BytesReceived, &s.Stats.BytesSent
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(upstream, in); done <- struct{}{} }()
	go func() { _, _ = io.Copy(in, upstream); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
