//go:build !slim || actions

// Receives ring, notify and vibrate requests from paired devices (POST /v1/ring).
package server

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"covey/internal/ring"
)

func (s *Server) receiveRing(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if s.Ring == nil {
		fail(w, http.StatusNotFound, "ring_unavailable")
		return
	}
	peer := peerID(r)
	if enabled, allowed, err := s.Store.CheckPeerACL(r.Context(), peer, ring.ACLResource); err != nil || (enabled && !allowed) {
		fail(w, http.StatusForbidden, "ring_not_allowed")
		return
	}
	var req ring.Request
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "invalid_ring")
		return
	}
	req, err := req.Normalize()
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_ring_mode")
		return
	}
	e := ring.Event{Mode: req.Mode, Message: req.Message, FromID: peer, At: time.Now().UnixMilli()}
	if p, err := s.Store.Peer(peer); err == nil {
		e.From = p.Name
	}
	if err := s.Ring(r.Context(), e); err != nil {
		fail(w, http.StatusInternalServerError, "ring_failed")
		return
	}
	send(w, http.StatusAccepted, map[string]string{"status": "delivered", "mode": e.Mode})
}
