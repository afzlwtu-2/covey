// Serves this device's agent chats to paired devices that hold its "Terminal and commands" grant (`/v1/chat/…`), so a phone sees and steers chats running on the laptop and the other way round.
package server

import (
	"io"
	"net/http"
	"strings"

	"covey/internal/storage"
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
	if updateSharePath(r.Method, r.URL.Path) {
		// Paired devices on LAN can automatically sync verified tools, Termux packages,
		// universal models, and Covey updates without extra per-feature authorization.
	} else if hubPath(r.URL.Path) {
		// The Agent Hub has its own grant: names only, read or manage.
		need := hubNeed(r.Method, r.URL.Path)
		level, err := s.Store.HubAccess(r.Context(), peerID(r))
		if err != nil || !storage.HubAllows(level, need) {
			failMessage(w, http.StatusForbidden, "hub_access_required",
				"Turn on Agent Hub ("+hubLevelName(need)+") for this device on the other one first.")
			return
		}
	} else if access, err := s.Store.AgentSSHAccess(r.Context(), peerID(r), ""); err != nil || !access.Allowed {
		// Running a coding agent is running commands: the same grant as a terminal.
		failMessage(w, http.StatusForbidden, "ssh_approval_required",
			"Turn on Terminal and commands for this device on the other one first.")
		return
	}
	// A peer controlling a hosted chat also needs Hub read access to unlock it.
	if strings.HasPrefix(r.URL.Path, chatPrefix+"/sessions/") && strings.HasSuffix(r.URL.Path, "/credentials") {
		if level, err := s.Store.HubAccess(r.Context(), peerID(r)); err != nil || !storage.HubAllows(level, storage.HubRead) {
			failMessage(w, http.StatusForbidden, "hub_access_required",
				"On the device running this chat, open Devices, select this device, then set Access → Agent Hub to Read or Manage.")
			return
		}
	}
	if r.URL.Path != chatPrefix && !strings.HasPrefix(r.URL.Path, chatPrefix+"/") {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	// Tell the chat API the request is from a paired device (its window is not here), and
	// how much of the Agent Hub it may use.
	r.Header.Set(chatPeerHeader, peerID(r))
	r.Header.Del(chatHubHeader)
	if level, err := s.Store.HubAccess(r.Context(), peerID(r)); err == nil {
		r.Header.Set(chatHubHeader, level)
	}
	if projectArchive(r.URL.Path) || updateSharePath(r.Method, r.URL.Path) {
		w = chatStreamWriter{ResponseWriter: w, output: beginStreamDownload(w)}
	}
	if r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/attachments") || projectReturn(r.URL.Path)) {
		// A file can take longer than the server's read timeout: keep the deadline moving
		// while its bytes arrive.
		body, done := beginStreamUpload(w, r.Body)
		r.Body = readCloser{body, r.Body}
		defer done()
	}
	s.Chat.ServeHTTP(w, r)
}

type chatStreamWriter struct {
	http.ResponseWriter
	output io.Writer
}

func (w chatStreamWriter) Write(p []byte) (int, error) { return w.output.Write(p) }

func projectReturn(path string) bool {
	return strings.HasPrefix(path, chatPrefix+"/projects/loan/") && strings.HasSuffix(path, "/return")
}

func projectArchive(path string) bool {
	return strings.HasPrefix(path, chatPrefix+"/projects/loan/") && strings.HasSuffix(path, "/archive")
}

// chatMaxAttachment is agentchat's limit for one attached file (64 MiB).
const chatMaxAttachment = 64 << 20

// chatBodyLimit caps a POST to the chat API: an attached file, or a JSON request.
func chatBodyLimit(path string) int64 {
	if projectReturn(path) {
		return (4 << 30) + (64 << 20)
	}
	if strings.HasSuffix(path, "/attachments") {
		return chatMaxAttachment + 1
	}
	return 1 << 20
}

type readCloser struct {
	io.Reader
	io.Closer
}

// chatPeerHeader is agentchat.PeerHeader.
const chatPeerHeader = "X-Covey-Peer"

// chatHubHeader is agentchat.HubAccessHeader: the paired device's Agent Hub level.
const chatHubHeader = "X-Covey-Hub-Access"

func hubPath(p string) bool {
	return p == chatPrefix+"/hub" || strings.HasPrefix(p, chatPrefix+"/hub/")
}

func updateSharePath(method, p string) bool {
	if method != http.MethodGet {
		return false
	}
	const base = chatPrefix + "/updates/"
	return p == base+"offer" ||
		strings.HasPrefix(p, base+"bundle/") ||
		strings.HasPrefix(p, base+"deb/") ||
		strings.HasPrefix(p, base+"model/") ||
		strings.HasPrefix(p, base+"covey/")
}

// hubNeed is the Agent Hub level a request needs: listing names, reading Markdown or a
// credential's value (still behind the store's own unlock), or changing anything.
func hubNeed(method, p string) string {
	sub := strings.TrimPrefix(p, chatPrefix+"/hub")
	switch {
	case method == http.MethodGet && (sub == "" || sub == "/store" || sub == "/secrets" || sub == "/mcp"):
		return storage.HubNames
	case method == http.MethodGet && (sub == "/file" || sub == "/secrets/item"):
		return storage.HubRead
	case method == http.MethodPost && (sub == "/store/unlock" || sub == "/secrets/lease" || sub == "/secrets/file"):
		return storage.HubRead
	case method == http.MethodPost && sub == "/secrets/item":
		// A leased token's holder writes the refreshed value back; anything else needs manage
		// (agentchat.WriteSecret decides with the level this server passes on).
		return storage.HubRead
	case method == http.MethodDelete && sub == "/secrets/lease":
		return storage.HubRead
	}
	return storage.HubManage
}

func hubLevelName(need string) string {
	switch need {
	case storage.HubNames:
		return "names only"
	case storage.HubRead:
		return "read"
	}
	return "manage"
}
