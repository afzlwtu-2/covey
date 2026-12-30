//go:build !slim || developer

// Serves Developer Mode to paired devices: with the switch on here and terminal access granted, a device can read this app's logs and errors and drive its screens.
package server

import (
	"context"
	"covey/internal/opgrant"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"covey/internal/devmode"
)

func (s *Server) developer(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if s.StateDir == "" {
		fail(w, http.StatusNotFound, "developer_unavailable")
		return
	}
	peer := peerID(r)
	// Driving the app is terminal-level access: the same grant as Agent SSH, or an operator
	// grant with the dev scope (an agent in a chat this device operates).
	if access, err := s.Store.AgentSSHAccess(r.Context(), peer, ""); (err != nil || !access.Allowed) && !s.operatorAllows(r, opgrant.ScopeDev) {
		failMessage(w, http.StatusForbidden, "ssh_approval_required",
			"Turn on Terminal and commands for this device on the other one first.")
		return
	}
	var req devmode.Request
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.Op() == "" {
		fail(w, http.StatusBadRequest, "invalid_developer_request")
		return
	}
	if req.Op() != "status" && !devmode.Enabled(s.StateDir) {
		failMessage(w, http.StatusForbidden, "developer_mode_off", devmode.ErrOff.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	msg, _ := json.Marshal(map[string]string{"developer_request": peer[:min(12, len(peer))], "op": req.Op()})
	fmt.Fprintln(os.Stderr, string(msg))
	out, err := devmode.Handle(ctx, s.StateDir, req)
	switch {
	case errors.Is(err, devmode.ErrOff):
		failMessage(w, http.StatusForbidden, "developer_mode_off", err.Error())
		return
	case errors.Is(err, devmode.ErrAppNotRunning):
		failMessage(w, http.StatusServiceUnavailable, "app_not_running", err.Error())
		return
	case err != nil:
		failMessage(w, http.StatusBadGateway, "developer_request_failed", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Covey-Version", "1")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func init() {
	programParts["developer"] = programPart{
		routes: func(s *Server, mux *http.ServeMux) {
			mux.HandleFunc("POST "+devmode.Path, s.developer)
		},
	}
}
