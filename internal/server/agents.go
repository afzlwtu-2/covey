//go:build !slim || agents

// Serves a paired device's chat alerts: its subscription (on, paused, off) and answers sent from a chat alert's notification.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"covey/internal/agentwatch"
)

// agentsCaller admits a paired device that may open a terminal here: watching and answering
// agents is terminal access. request marks a refused device's request for the owner.
func (s *Server) agentsCaller(w http.ResponseWriter, r *http.Request, request bool) (string, bool) {
	if !s.paired(r) {
		fail(w, http.StatusForbidden, "unpaired_device")
		return "", false
	}
	if s.Agents == nil {
		fail(w, http.StatusNotFound, "agents_unavailable")
		return "", false
	}
	peer := peerID(r)
	action := ""
	if request {
		action = "request"
	}
	if access, err := s.Store.AgentSSHAccess(r.Context(), peer, action); err != nil || !access.Allowed {
		failMessage(w, http.StatusForbidden, "ssh_approval_required",
			"Turn on Terminal and commands for this device on the other one first.")
		return "", false
	}
	return peer, true
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.agentsCaller(w, r, false)
	if !ok {
		return
	}
	s.noteCallerEndpoint(r, peer)
	state := agentwatch.Off
	if sub, found := agentwatch.Subscribers(s.Agents.State)[peer]; found {
		state = sub.State
	}
	// Terminal agents are no longer watched; "agents" stays empty for older apps.
	out := map[string]any{"subscription": state, "agents": []any{}}
	if host, err := os.Hostname(); err == nil {
		out["host"] = host
	}
	send(w, http.StatusOK, out)
}

func (s *Server) setAgentSubscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		State string `json:"state"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "invalid_subscription")
		return
	}
	var peer string
	if req.State == agentwatch.Off {
		// Leaving needs no grant: a device whose terminal access was taken away can still stop.
		if !s.paired(r) {
			fail(w, http.StatusForbidden, "unpaired_device")
			return
		}
		if s.Agents == nil {
			fail(w, http.StatusNotFound, "agents_unavailable")
			return
		}
		peer = peerID(r)
	} else {
		var ok bool
		if peer, ok = s.agentsCaller(w, r, true); !ok {
			return
		}
		s.noteCallerEndpoint(r, peer)
	}
	name := ""
	if p, err := s.Store.Peer(peer); err == nil {
		name = p.Name
	}
	sub, err := agentwatch.SetSubscriber(s.Agents.State, peer, name, req.State)
	if errors.Is(err, agentwatch.ErrState) {
		fail(w, http.StatusBadRequest, "invalid_subscription")
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, "subscription_write_failed")
		return
	}
	send(w, http.StatusOK, map[string]any{"subscription": sub.State})
}

func (s *Server) answerAgent(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.agentsCaller(w, r, false)
	if !ok {
		return
	}
	var ans agentwatch.Answer
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&ans); err != nil {
		fail(w, http.StatusBadRequest, "invalid_answer")
		return
	}
	if !strings.HasPrefix(ans.Agent, "chat:") {
		// Answers into terminal agents' tmux panes were retired with their alerts.
		fail(w, http.StatusNotFound, "agent_gone")
		return
	}
	s.answerChatAlert(w, r, peer, ans)
}

// answerChatAlert hands an answer from a chat alert's notification to the chat API (same
// grant as /v1/chat: Terminal and commands, checked by agentsCaller).
func (s *Server) answerChatAlert(w http.ResponseWriter, r *http.Request, peer string, ans agentwatch.Answer) {
	if s.Chat == nil {
		fail(w, http.StatusNotFound, "chat_unavailable")
		return
	}
	body, _ := json.Marshal(map[string]string{"agent": ans.Agent, "option": ans.Option, "text": ans.Text})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, chatPrefix+"/alert-answer", bytes.NewReader(body))
	if err != nil {
		fail(w, http.StatusInternalServerError, "answer_failed")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(chatPeerHeader, peer)
	msg, _ := json.Marshal(map[string]string{"chat_answer": peer[:min(12, len(peer))]})
	fmt.Fprintln(os.Stderr, string(msg))
	s.Chat.ServeHTTP(w, req)
}
