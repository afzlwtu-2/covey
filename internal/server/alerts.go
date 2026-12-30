//go:build !slim || agents

// Receives "an agent needs you" alerts from paired devices this one subscribed to, or started agent chats on (POST /v1/alerts).
package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"covey/internal/agentwatch"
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
	chatOnly := false
	if s.Agents != nil {
		// Alerts come only from devices this one subscribed to; asking for them is the
		// permission, so the text grant is not needed. A pause stops them here too.
		// A chat this device started there is the exception: its alerts come unasked.
		switch agentwatch.FollowState(s.Agents.State, peer) {
		case agentwatch.Paused:
			fail(w, http.StatusConflict, "alerts_paused")
			return
		case agentwatch.Off:
			if _, started := agentwatch.Started(s.Agents.State)[peer]; !started {
				fail(w, http.StatusConflict, "not_subscribed")
				return
			}
			chatOnly = true
		}
	} else if enabled, allowed, err := s.Store.CheckPeerACL(r.Context(), peer, alerts.ACLResource); err != nil || (enabled && !allowed) {
		fail(w, http.StatusForbidden, "acl_denied")
		return
	}
	var a alerts.Alert
	dec := json.NewDecoder(io.LimitReader(r.Body, 16384))
	if err := dec.Decode(&a); err != nil {
		fail(w, http.StatusBadRequest, "invalid_alert")
		return
	}
	if chatOnly && (a.Chat == "" || a.Source != "chat") {
		// Without a subscription, only alerts about agent chats are let in.
		fail(w, http.StatusConflict, "not_subscribed")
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
