// HTTP API under /v1/chat/updates (served beside the chat API, so paired devices reach it with the same Terminal and commands grant): status, check, update now, settings, and the LAN offer, bundles and package files.
package toolupdate

import (
	"context"
	"covey/internal/httputil"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Prefix is the API's path.
const Prefix = "/v1/chat/updates"

// Mount serves the updates API in front of next (the chat API).
func (m *Manager) Mount(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Prefix, func(w http.ResponseWriter, r *http.Request) { send(w, m.Status()) })
	mux.HandleFunc("POST "+Prefix+"/check", func(w http.ResponseWriter, r *http.Request) {
		m.Check(r.Context())
		if m.Peers != nil && on(m.Settings().FromPeers) {
			m.findPeers(r.Context())
		}
		send(w, m.Status())
	})
	mux.HandleFunc("POST "+Prefix+"/events/seen", func(w http.ResponseWriter, r *http.Request) {
		m.SeeEvents()
		send(w, m.Status())
	})
	mux.HandleFunc("PUT "+Prefix+"/settings", func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		if err := httputil.DecodeJSON(r, 1<<16, &s); err != nil {
			fail(w, http.StatusBadRequest, "invalid settings")
			return
		}
		if err := m.SaveSettings(s); err != nil {
			fail(w, code(err), err.Error())
			return
		}
		send(w, m.Status())
	})
	mux.HandleFunc("POST "+Prefix+"/tools/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := toolByID(id); !ok {
			fail(w, http.StatusNotFound, "unknown tool")
			return
		}
		if st := m.Status(); st.Running != "" {
			fail(w, http.StatusConflict, st.Running+" is updating; try again when it is done")
			return
		}
		// Updates take minutes: it runs on, and the status shows how it went.
		go func() { _ = m.Update(context.WithoutCancel(r.Context()), id) }()
		httputil.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
	})
	mux.HandleFunc("GET "+Prefix+"/offer", func(w http.ResponseWriter, r *http.Request) { send(w, m.Offer()) })
	mux.HandleFunc("GET "+Prefix+"/bundle/{id}", func(w http.ResponseWriter, r *http.Request) {
		longWrite(w)
		path, sum, err := m.Bundle(r.PathValue("id"))
		if err != nil {
			fail(w, code(err), err.Error())
			return
		}
		serveFile(w, r, path, sum)
	})
	mux.HandleFunc("GET "+Prefix+"/deb/{file}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if strings.ContainsAny(name, "/\\") || !strings.HasSuffix(name, ".deb") || strings.HasPrefix(name, ".") {
			fail(w, http.StatusBadRequest, "bad package name")
			return
		}
		longWrite(w)
		path := filepath.Join(m.debDir(), name)
		sum, err := fileXXH64(path)
		if err != nil {
			fail(w, http.StatusNotFound, "no such package")
			return
		}
		serveFile(w, r, path, sum)
	})
	m.mountLANSyncRoutes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == Prefix || strings.HasPrefix(r.URL.Path, Prefix+"/") {
			mux.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// longWrite lifts the server's write timeout: a bundle of several hundred megabytes is built
// and sent over Wi-Fi.
func longWrite(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Minute))
}

func serveFile(w http.ResponseWriter, r *http.Request, path, sum string) {
	f, err := os.Open(path)
	if err != nil {
		fail(w, http.StatusNotFound, "gone")
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Covey-XXH64", sum)
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	_, _ = io.Copy(w, f)
}

func code(err error) int {
	if errors.Is(err, ErrBadRequest) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func send(w http.ResponseWriter, v any) {
	httputil.WriteJSON(w, http.StatusOK, v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	httputil.WriteError(w, status, http.StatusText(status), msg)
}
