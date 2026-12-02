package server

import (
	"context"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"time"
)

// T3Endpoint is this device's T3 Code server as Covey reaches it: loopback port and the bearer
// token Covey holds. ok is false when no server is set up or it is not shared with peers.
type T3Endpoint struct {
	Port  int
	Token string
}

// T3PathPrefix carries HTTP and WebSocket traffic for the Agents tab to this device's T3 server.
const T3PathPrefix = "/v1/t3/"

const agentsACLResource = "agents"

// t3Proxy forwards a paired, permitted peer's requests to the loopback T3 server and adds
// Covey's bearer token. The peer never sees the token; Covey's mTLS, pairing, ACL and
// revocation are the access control.
func (s *Server) t3Proxy(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	if s.T3 == nil {
		fail(w, 404, "agents_unavailable")
		return
	}
	ep, ok := s.T3(r.Context())
	if !ok {
		fail(w, 403, "agents_not_shared")
		return
	}
	peer := peerID(r)
	if enabled, allowed, err := s.Store.CheckPeerACL(r.Context(), peer, agentsACLResource); err != nil || (enabled && !allowed) {
		fail(w, 403, "acl_denied")
		return
	}
	// WebSocket sessions are long-lived: lift the server's request deadlines for this
	// stream, and end it as soon as the peer is revoked or loses permission.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, shared := s.T3(ctx)
				enabled, allowed, err := s.Store.CheckPeerACL(ctx, peer, agentsACLResource)
				if !s.pairedID(peer) || !shared || err != nil || (enabled && !allowed) {
					cancel()
					return
				}
			}
		}
	}()
	target := "127.0.0.1:" + strconv.Itoa(ep.Port)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = target
			pr.Out.URL.Path = "/" + strings.TrimPrefix(pr.In.URL.Path, T3PathPrefix)
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target
			pr.Out.Header.Del("X-DeviceBridge-Version")
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Set("Authorization", "Bearer "+ep.Token)
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			fail(w, 502, "agent_server_unreachable")
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (s *Server) pairedID(id string) bool {
	p, err := s.Store.Peer(id)
	return err == nil && p.Status == "paired"
}
