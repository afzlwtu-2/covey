package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// NotifyPath delivers an alert from a paired device, such as "Claude needs your approval".
const NotifyPath = "/v1/notify"

const notifyACLResource = "notify"

// Notification is an alert forwarded between paired devices.
type Notification struct {
	Title  string `json:"title"`
	Body   string `json:"body,omitempty"`
	Source string `json:"source,omitempty"` // claude, codex, agy, terminal, t3, …
	Kind   string `json:"kind,omitempty"`   // question, approval, done, failed, bell
	From   string `json:"from,omitempty"`   // sender device name (set by the receiver)
	FromID string `json:"from_id,omitempty"`
	At     int64  `json:"at,omitempty"`
	// Agent names the Agents-tab agent behind the alert (for example "t3:<thread>"). It is used
	// on the sending device only and is never sent or accepted over the network.
	Agent string `json:"-"`
}

func clip(s string, n int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' {
			return ' '
		}
		return r
	}, s))
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Sanitize bounds and cleans a notification's fields.
func (n Notification) Sanitize() Notification {
	n.Title = clip(n.Title, 120)
	n.Body = clip(n.Body, 600)
	n.Source = clip(strings.ToLower(n.Source), 24)
	n.Kind = clip(strings.ToLower(n.Kind), 24)
	if n.Title == "" {
		n.Title = "Agent alert"
	}
	return n
}

func (s *Server) notify(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	if s.Notify == nil {
		fail(w, 404, "notifications_unavailable")
		return
	}
	peer := peerID(r)
	if enabled, allowed, err := s.Store.CheckPeerACL(r.Context(), peer, notifyACLResource); err != nil || (enabled && !allowed) {
		fail(w, 403, "acl_denied")
		return
	}
	var n Notification
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&n); err != nil {
		fail(w, 400, "invalid_notification")
		return
	}
	n = n.Sanitize()
	n.FromID = peer
	if p, err := s.Store.Peer(peer); err == nil {
		n.From = p.Name
	}
	n.At = time.Now().Unix()
	if err := s.Notify(r.Context(), n); err != nil {
		fail(w, 503, "notifications_off")
		return
	}
	send(w, 202, map[string]string{"status": "delivered"})
}
