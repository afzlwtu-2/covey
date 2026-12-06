package server

import (
	"context"
	"net/http"
	"time"
)

// AgentsPathPrefix carries covey-agents/1 (docs/AGENTS_ACP.md) for paired devices: a peer
// calls /v1/agents/v1/<path> for this device's agents/v1/<path>.
const AgentsPathPrefix = "/v1/agents/"

// agentsRoute serves this device's built-in ACP agent host to a paired, permitted peer:
// paired + `agents share on` + ACL resource "agents". Streams outlive the server's request
// deadlines and end within seconds of revocation or unsharing.
func (s *Server) agentsRoute(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	if s.Agents == nil {
		fail(w, 404, "agents_unavailable")
		return
	}
	shared := func(ctx context.Context) bool { return s.AgentsShared != nil && s.AgentsShared(ctx) }
	if !shared(r.Context()) {
		fail(w, 403, "agents_not_shared")
		return
	}
	peer := peerID(r)
	if !s.agentsACLAllows(r.Context(), peer) {
		fail(w, 403, "acl_denied")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go s.watchPeerAccess(ctx, cancel, peer, shared)
	http.StripPrefix("/v1/agents/v1", s.Agents).ServeHTTP(w, r.WithContext(ctx))
}

func (s *Server) agentsACLAllows(ctx context.Context, peer string) bool {
	enabled, allowed, err := s.Store.CheckPeerACL(ctx, peer, agentsACLResource)
	return err == nil && (!enabled || allowed)
}

// watchPeerAccess cancels a long-lived request once the peer is revoked, loses the ACL grant,
// or the feature stops being shared.
func (s *Server) watchPeerAccess(ctx context.Context, cancel context.CancelFunc, peer string, shared func(context.Context) bool) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !s.pairedID(peer) || !shared(ctx) || !s.agentsACLAllows(ctx, peer) {
				cancel()
				return
			}
		}
	}
}
