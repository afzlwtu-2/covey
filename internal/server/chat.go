// Serves this device's agent chats to paired devices that hold its "Terminal and commands" grant (`/v1/chat/…`), so a phone sees and steers chats running on the laptop and the other way round.
package server

import (
	"net/http"
	"strings"
)

// ChatFeature tells paired devices that this one serves agent chats.
const ChatFeature = "agent-chat-v1"

// chatPrefix is agentchat.Prefix; kept here so the server does not import the chat runtime.
const chatPrefix = "/v1/chat"

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return
	}
	if s.Chat == nil {
		fail(w, http.StatusNotFound, "chat_unavailable")
		return
	}
	// Running a coding agent is running commands: the same grant as a terminal.
	if access, err := s.Store.AgentSSHAccess(r.Context(), peerID(r), ""); err != nil || !access.Allowed {
		failMessage(w, http.StatusForbidden, "ssh_approval_required",
			"Turn on Terminal and commands for this device on the other one first.")
		return
	}
	if r.URL.Path != chatPrefix && !strings.HasPrefix(r.URL.Path, chatPrefix+"/") {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	// Tell the chat API the request is from a paired device (its window is not here).
	r.Header.Set(chatPeerHeader, peerID(r))
	s.Chat.ServeHTTP(w, r)
}

// chatPeerHeader is agentchat.PeerHeader.
const chatPeerHeader = "X-Covey-Peer"
