package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"

	"covey/internal/storage"
	"covey/protocol"
)

// introduce pairs this device with another device on the word of a paired device the owner
// allowed to introduce (the "introduce" access). See storage.AddIntroducedPeer.
func (s *Server) introduce(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	introducer := peerID(r)
	if !s.Store.MayIntroduce(r.Context(), introducer) {
		fail(w, 403, "introduce_not_allowed")
		return
	}
	var req protocol.IntroduceRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, 400, "invalid_introduction")
		return
	}
	if req.Peer.ID == s.Identity.ID {
		fail(w, 400, "cannot_introduce_this_device_to_itself")
		return
	}
	switch req.Action {
	case "add":
		granted, already, err := s.Store.AddIntroducedPeer(r.Context(), introducer, req.Peer.ID, protocol.DeviceDisplayName(req.Peer.Name), req.Access, req.Group)
		if err != nil {
			fail(w, 403, "introduction_refused")
			return
		}
		if already {
			send(w, 200, protocol.IntroduceResponse{Status: "already"})
			return
		}
		s.hintIntroducedEndpoints(req)
		send(w, 200, protocol.IntroduceResponse{Status: "introduced", Access: granted})
	case "remove":
		if err := s.Store.RemoveIntroducedPeer(r.Context(), introducer, req.Peer.ID); err != nil {
			fail(w, 403, "introduction_refused")
			return
		}
		send(w, 200, protocol.IntroduceResponse{Status: "removed"})
	default:
		fail(w, 400, "invalid_introduction")
	}
}

// hintIntroducedEndpoints remembers the addresses the introducer knew for the new device. They
// are hints only: nothing is marked verified until a connection to that device succeeds.
func (s *Server) hintIntroducedEndpoints(req protocol.IntroduceRequest) {
	valid := func(hostport string) bool {
		_, port, err := net.SplitHostPort(hostport)
		return err == nil && port != "" && len(hostport) <= 255
	}
	conn := storage.Connection{Transport: "lan", PreferredTransport: "auto", FallbackApproved: true, FallbackTransports: []string{"lan"}}
	if valid(req.LAN) {
		conn.LanEndpoint = req.LAN
	}
	if valid(req.Tailnet) {
		conn.TailnetEndpoint = req.Tailnet
		conn.FallbackTransports = append(conn.FallbackTransports, "tailnet")
	}
	if conn.LanEndpoint == "" && conn.TailnetEndpoint == "" {
		return
	}
	_, _ = s.Store.Connection(req.Peer.ID, &conn)
}
