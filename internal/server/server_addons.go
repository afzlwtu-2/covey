// A Server Agent's services for the owner's devices (GET/POST /v1/addons/server): a device tells it which add-ons it has, and the matching server parts come and go with them.
package server

import (
	"covey/internal/features"
	"covey/internal/storage"
	"covey/protocol"
	"encoding/json"
	"io"
	"net/http"
	"slices"
)

func (s *Server) serverAddons(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if s.ServerAgent == nil || !s.ServerAgent() {
		fail(w, http.StatusNotFound, "not_a_server_agent")
		return
	}
	// A device that may open a shell here can already change these choices, so this grants
	// nothing new. It counts while the Terminal service itself is off.
	access, err := s.Store.AgentSSHAccess(r.Context(), peerID(r), "")
	if err != nil || !access.Allowed || !s.agentSSHEnabled(r.Context()) {
		fail(w, http.StatusForbidden, "server_addons_denied")
		return
	}
	var u storage.ServerNeedsUpdate
	if r.Method == http.MethodPost {
		var req protocol.ServerAddonsRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, "invalid_server_addons")
			return
		}
		for _, id := range append(slices.Clone(req.On), req.Off...) {
			if !slices.ContainsFunc(features.ServerParts, func(p features.ServerPart) bool { return p.ID == id }) {
				fail(w, http.StatusBadRequest, "unknown_server_addon")
				return
			}
		}
		u.On, u.Off = req.On, req.Off
		if req.Wants != nil {
			u.Device, u.Wants = peerID(r), *req.Wants
		}
	}
	inv, needs, err := s.Store.UpdateServerNeeds(u)
	if err != nil {
		failMessage(w, http.StatusInternalServerError, "server_addons_failed", err.Error())
		return
	}
	if r.Method == http.MethodPost && !inv.Has("sync") && s.Sync != nil {
		_, _ = s.Sync.StopOwnedJobs("") // the same as turning Folder sync off on the server itself
	}
	out := protocol.ServerAddons{Addons: []protocol.ServerAddon{}}
	for _, p := range features.ServerParts {
		a := protocol.ServerAddon{ID: p.ID, Name: p.Name, About: p.About, On: inv.Has(p.ID), UsedBy: []string{}}
		for id, wants := range needs.Devices {
			if slices.Contains(wants, p.For) {
				if peer, err := s.Store.Peer(id); err == nil {
					a.UsedBy = append(a.UsedBy, peer.Name)
				}
			}
		}
		slices.Sort(a.UsedBy)
		out.Addons = append(out.Addons, a)
	}
	send(w, http.StatusOK, out)
}
