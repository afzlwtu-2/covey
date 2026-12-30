//go:build !slim || files

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"covey/internal/filesproviders"
	"covey/internal/sshserver"
	"covey/protocol"
)

func (s *Server) terminalFilesReady() bool {
	return sshserver.WorkspaceSupported(s.StateDir)
}

func (s *Server) terminalFilesAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return false
	}
	if !s.agentSSHEnabled(r.Context()) || !s.terminalFilesReady() {
		fail(w, http.StatusServiceUnavailable, "terminal_workspace_unavailable")
		return false
	}
	access, err := s.Store.AgentSSHAccess(r.Context(), peerID(r), "")
	if err != nil || !access.Allowed {
		fail(w, http.StatusForbidden, "ssh_approval_required")
		return false
	}
	return true
}

func (s *Server) terminalFolders(w http.ResponseWriter, r *http.Request) {
	if !s.terminalFilesAllowed(w, r) {
		return
	}
	peer := peerID(r)
	var roots []*filesproviders.Native
	for _, provider := range s.Files.All() {
		if native, ok := provider.(*filesproviders.Native); ok &&
			s.Store.Authorized(peer, native.ID(), "browse", 0) == nil {
			roots = append(roots, native)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	result := protocol.TerminalFolders{Folders: []protocol.TerminalFolder{}}
	paths := sshserver.WorkspaceDirectories(ctx, s.StateDir, peer)
	for _, absolute := range paths.Paths {
		var best protocol.TerminalFolder
		for _, root := range roots {
			if relative, ok := root.RelativeDirectory(ctx, absolute); ok &&
				(best.Root == "" || len(relative) < len(best.Path)) {
				best = protocol.TerminalFolder{Root: root.ID(), Path: relative}
			}
		}
		if best.Root != "" {
			result.Folders = append(result.Folders, best)
			if absolute == paths.Current {
				result.Current = &best
			}
		}
	}
	send(w, http.StatusOK, result)
}

func (s *Server) terminalOpenFolder(w http.ResponseWriter, r *http.Request) {
	if !s.terminalFilesAllowed(w, r) {
		return
	}
	var target protocol.TerminalFolder
	decoder := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&target) != nil || filesproviders.ValidPath(target.Path) != nil {
		fail(w, http.StatusBadRequest, "invalid_terminal_folder")
		return
	}
	peer := peerID(r)
	provider, ok := s.Files.Get(target.Root)
	if !ok || s.Store.Authorized(peer, target.Root, "browse", 0) != nil {
		fail(w, http.StatusForbidden, "root_not_authorized")
		return
	}
	native, ok := provider.(*filesproviders.Native)
	if !ok {
		fail(w, http.StatusBadRequest, "terminal_needs_native_folder")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	directory, err := native.OpenSyncDirectory(ctx, target.Path)
	if err != nil {
		fail(w, http.StatusBadRequest, "terminal_folder_unavailable")
		return
	}
	defer directory.Close()
	if s.Store.Audit(peer, "open-terminal-folder", native.ID()+":"+target.Path) != nil {
		fail(w, http.StatusInternalServerError, "audit_unavailable")
		return
	}
	if err := sshserver.WorkspaceOpenDirectory(ctx, s.StateDir, peer, directory); err != nil {
		fail(w, http.StatusServiceUnavailable, "terminal_workspace_open_failed")
		return
	}
	send(w, http.StatusOK, map[string]bool{"opened": true})
}
