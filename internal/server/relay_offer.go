package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"covey/internal/storage"
	"covey/protocol"
)

// relayOffer saves the relays a relay owner offers. Only the owner device itself may
// offer (the fleet is its ID), and a device that uses another owner's relays keeps them.
// The relay still admits this device only under the owner's signed policy.
func (s *Server) relayOffer(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	var req protocol.RelayOffer
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil || len(req.Relays) == 0 || len(req.Relays) > 16 {
		fail(w, 400, "invalid_relay_offer")
		return
	}
	if req.Fleet != peerID(r) {
		fail(w, 403, "relay_offer_not_owner")
		return
	}
	relays := make([]storage.RelayEndpoint, 0, len(req.Relays))
	for _, e := range req.Relays {
		relays = append(relays, storage.RelayEndpoint{Name: e.Name, URL: e.URL, Fallback: e.Fallback})
	}
	status, err := s.Store.JoinRelayFleet(r.Context(), req.Fleet, relays, false)
	if errors.Is(err, storage.ErrOtherRelayFleet) {
		fail(w, 409, "other_relay_owner")
		return
	}
	if err != nil {
		fail(w, 400, "invalid_relay_offer")
		return
	}
	send(w, 200, protocol.RelayOfferResponse{Status: status})
}
