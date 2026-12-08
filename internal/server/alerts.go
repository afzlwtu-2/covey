// Receives "an agent needs you" alerts from paired devices (POST /v1/alerts).
package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"covey/internal/alerts"
)

func (s *Server) receiveAlert(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if s.Alerts == nil {
		fail(w, http.StatusNotFound, "alerts_unavailable")
		return
	}
	peer := peerID(r)
	if enabled, allowed, err := s.Store.CheckPeerACL(r.Context(), peer, alerts.ACLResource); err != nil || (enabled && !allowed) {
		fail(w, http.StatusForbidden, "acl_denied")
		return
	}
	var a alerts.Alert
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	if err := dec.Decode(&a); err != nil {
		fail(w, http.StatusBadRequest, "invalid_alert")
		return
	}
	a.FromID = peer
	a.From = ""
	if p, err := s.Store.Peer(peer); err == nil {
		a.From = p.Name
	}
	a.At = time.Now().UnixMilli()
	a = a.Sanitize()
	fresh, err := s.Alerts(r.Context(), a)
	switch {
	case errors.Is(err, alerts.ErrOff):
		fail(w, http.StatusConflict, "alerts_off")
	case err != nil:
		fail(w, http.StatusInternalServerError, "alert_write_failed")
	default:
		status := "delivered"
		if !fresh {
			status = "duplicate"
		}
		send(w, http.StatusAccepted, map[string]string{"status": status, "id": a.ID})
	}
}
