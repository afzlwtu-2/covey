package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// APIVersion is the contract in docs/AGENTS_ACP.md.
const APIVersion = "covey-agents/1"

const maxBodyBytes = maxPromptBytes + 64<<10

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Covey-Agents-API", APIVersion)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeJSON(w, ae.status, map[string]string{"code": ae.code, "message": ae.message})
		return
	}
	writeJSON(w, 500, map[string]string{"code": "internal_error", "message": err.Error()})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return errf(413, "body_too_large", "request body too large")
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, v); err != nil { // unknown fields are ignored
		return errf(400, "bad_request", "invalid JSON body")
	}
	return nil
}

// Handler serves covey-agents/1 with paths relative to `agents/v1` (mount with
// http.StripPrefix). Access control belongs to the caller: the loopback gateway token or the
// mTLS peer route.
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /providers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"providers": m.Providers(r.Context())})
	})
	mux.HandleFunc("GET /providers/{id}/external", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.ExternalSessions(r.Context(), r.PathValue("id"), r.URL.Query().Get("cursor"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, list)
	})
	mux.HandleFunc("GET /dirs", m.dirs)
	mux.HandleFunc("GET /setup", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, m.Setup(r.Context()))
	})
	mux.HandleFunc("PUT /setup", func(w http.ResponseWriter, r *http.Request) {
		var u SetupUpdate
		if err := decodeBody(w, r, &u); err != nil {
			writeErr(w, err)
			return
		}
		st, err := m.UpdateSetup(r.Context(), u)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, st)
	})
	mux.HandleFunc("POST /setup/providers/{id}/install", func(w http.ResponseWriter, r *http.Request) {
		if err := m.StartInstall(r.Context(), r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, m.Setup(r.Context()))
	})
	mux.HandleFunc("GET /sessions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"sessions": m.List()})
	})
	mux.HandleFunc("POST /sessions", func(w http.ResponseWriter, r *http.Request) {
		var req CreateRequest
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		id, err := m.Create(req)
		if err != nil && id == "" {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"id": id})
	})
	withSession := func(f func(http.ResponseWriter, *http.Request, *Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s := m.session(r.PathValue("id"))
			if s == nil {
				writeErr(w, errf(404, "session_not_found", "no such session"))
				return
			}
			f(w, r, s)
		}
	}
	mux.HandleFunc("POST /sessions/{id}/prompt", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		var req struct {
			Text string `json:"text"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if err := s.enqueue(req.Text); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("POST /sessions/{id}/permission", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		var req struct {
			RequestID string `json:"requestId"`
			OptionID  string `json:"optionId"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if err := s.respond(req.RequestID, req.OptionID); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("POST /sessions/{id}/cancel", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		s.cancel()
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("POST /sessions/{id}/mode", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		var req struct {
			Mode string `json:"mode"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := s.setMode(ctx, req.Mode); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("POST /sessions/{id}/resume", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		if err := s.open(); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("POST /sessions/{id}/selection", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		var req struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := s.setSelection(ctx, req.Kind, req.Value); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("POST /sessions/{id}/mute", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		var req struct {
			Muted bool `json:"muted"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		s.setMuted(req.Muted)
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("GET /sessions/{id}/items", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		q := r.URL.Query()
		before, err := strconv.Atoi(q.Get("before"))
		if err != nil || before < 0 {
			writeErr(w, errf(400, "bad_request", "before must be a position of 0 or more"))
			return
		}
		limit, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			limit = 50
		}
		items, offset, total := s.page(before, limit)
		writeJSON(w, 200, map[string]any{"items": items, "offset": offset, "total": total})
	}))
	mux.HandleFunc("GET /tracked", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"agents": m.reg.Snapshot()})
	})
	mux.HandleFunc("POST /tracked", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key   string `json:"key"`
			Muted *bool  `json:"muted"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		ok := m.reg.Track(req.Key)
		if ok && req.Muted != nil {
			ok = m.reg.SetMuted(req.Key, *req.Muted)
		}
		if !ok {
			writeErr(w, errf(400, "invalid_agent", "that agent cannot be tracked"))
			return
		}
		writeJSON(w, 200, struct{}{})
	})
	mux.HandleFunc("DELETE /sessions/{id}", withSession(func(w http.ResponseWriter, r *http.Request, s *Session) {
		s.end()
		writeJSON(w, 200, struct{}{})
	}))
	mux.HandleFunc("GET /events", m.events)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, errf(404, "not_found", "unknown agents API path"))
	})
	return mux
}

func (m *Manager) dirs(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		p = m.Home()
	}
	if !filepath.IsAbs(p) {
		writeErr(w, errf(400, "invalid_path", "path must be absolute"))
		return
	}
	p = filepath.Clean(p)
	entries, err := os.ReadDir(p)
	if err != nil {
		writeErr(w, errf(404, "unreadable_directory", "cannot read that directory"))
		return
	}
	dirs := []string{}
	for _, e := range entries {
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(p, e.Name())); err == nil && st.IsDir() {
				isDir = true
			}
		}
		if isDir {
			dirs = append(dirs, e.Name())
		}
		if len(dirs) >= 5000 {
			break
		}
	}
	slices.SortFunc(dirs, func(a, b string) int {
		ha, hb := strings.HasPrefix(a, "."), strings.HasPrefix(b, ".")
		if ha != hb {
			if ha {
				return 1
			}
			return -1
		}
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	writeJSON(w, 200, map[string]any{"path": p, "directories": dirs})
}

// events streams one session (with ?session=) or the session list over a WebSocket.
func (m *Manager) events(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	var s *Session
	if id := q.Get("session"); id != "" {
		if s = m.session(id); s == nil {
			writeErr(w, errf(404, "session_not_found", "no such session"))
			return
		}
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(4096)
	ctx := c.CloseRead(r.Context())

	var first []byte
	var sub *subscriber
	if s != nil {
		tail, _ := strconv.Atoi(q.Get("tail"))
		first, sub = s.subscribe(since, min(max(tail, 0), 500))
		defer s.unsubscribe(sub)
	} else {
		first, sub = m.subscribeList()
		defer m.unsubscribeList(sub)
	}
	write := func(b []byte) error {
		wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b)
	}
	if write(first) != nil {
		return
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.ctx.Done():
			_ = c.Close(websocket.StatusGoingAway, "agent host stopping")
			return
		case b, ok := <-sub.ch:
			if !ok {
				_ = c.Close(websocket.StatusTryAgainLater, "reconnect with since")
				return
			}
			if write(b) != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
