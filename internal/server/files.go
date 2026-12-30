//go:build !slim || files

// Serves this device's allowed folders to paired devices: roots, listings, ranges, manifests, tar and media streams.
package server

import (
	"context"
	"covey/internal/features"
	"covey/internal/files"
	"covey/internal/filesproviders"
	"covey/internal/transfer"
	"covey/protocol"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

type remoteFiles struct{ s *Server }

func (*remoteFiles) ID() string                     { return "remote-files-v1" }
func (*remoteFiles) ProtocolVersion() int           { return 1 }
func (*remoteFiles) RequiredGrants() []string       { return []string{"browse(root)", "read(root)"} }
func (*remoteFiles) RequiredCapabilities() []string { return []string{"filesystem.read"} }
func (*remoteFiles) FeatureFlags() []string {
	return []string{"roots", "list", "stat", "read-range", "manifest", "preview", "tar", "stream"}
}
func (*remoteFiles) RegisterUIActions() []features.Action {
	return []features.Action{{ID: "browse", Label: "Browse files", Icon: "folder", Location: "device-detail", RequiredGrants: []string{"browse(root)"}, RequiredCapabilities: []string{"filesystem.read"}}}
}
func (m *remoteFiles) RegisterBackend(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/files/roots", m.s.roots)
	mux.HandleFunc("GET /v1/files/list", m.s.list)
	mux.HandleFunc("GET /v1/files/stat", m.s.stat)
	mux.HandleFunc("GET /v1/files/range", m.s.read)
	mux.HandleFunc("GET /v1/files/preview", m.s.read)
	mux.HandleFunc("GET /v1/files/manifest", m.s.manifest)
	mux.HandleFunc("GET /v1/files/tar", m.s.tar)
	mux.HandleFunc("GET /v1/files/stream", m.s.stream)
	mux.HandleFunc("GET "+protocol.TerminalFilesPath, m.s.terminalFolders)
	mux.HandleFunc("POST "+protocol.TerminalFilesPath, m.s.terminalOpenFolder)
}
func (s *Server) roots(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	roots := []protocol.Root{}
	for _, p := range s.Files.All() {
		if s.Store.Authorized(peerID(r), p.ID(), "browse", 0) == nil {
			name := p.ID()
			switch name {
			case "phone_storage":
				name = "Internal storage"
			case "saf":
				name = "SAF"
			case "termux_home":
				name = "Termux Home"
			}
			n, native := p.(*filesproviders.Native)
			writable := native && s.termuxFilesAllowed(peerID(r), p.ID(), 0) == nil
			root := protocol.Root{ID: p.ID(), Name: name, Writable: writable}
			if native {
				root.Path = n.Base()
			}
			roots = append(roots, root)
		}
	}
	send(w, 200, roots)
}
func (s *Server) scoped(w http.ResponseWriter, r *http.Request, op string) (filesproviders.Provider, string, bool) {
	root := r.URL.Query().Get("root")
	p, ok := s.Files.Get(root)
	rel := r.URL.Query().Get("path")
	if !ok || s.Store.Authorized(peerID(r), root, op, 0) != nil {
		fail(w, 403, "root_not_authorized")
		return nil, "", false
	}
	if filesproviders.ValidPath(rel) != nil {
		fail(w, 400, "unsafe_path")
		return nil, "", false
	}
	return p, rel, true
}
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	p, rel, ok := s.scoped(w, r, "browse")
	if !ok {
		return
	}
	limit := 200
	if n := r.URL.Query().Get("limit"); n != "" {
		v, e := strconv.Atoi(n)
		if e != nil {
			fail(w, 400, "invalid_limit")
			return
		}
		limit = v
	}
	page, err := p.List(r.Context(), rel, r.URL.Query().Get("page"), limit)
	if err != nil {
		fail(w, 400, "listing_failed")
		return
	}
	if s.Store.Audit(peerID(r), "list", p.ID()+":"+rel) != nil {
		fail(w, 500, "audit_unavailable")
		return
	}
	send(w, 200, page)
}
func (s *Server) stat(w http.ResponseWriter, r *http.Request) {
	p, rel, ok := s.scoped(w, r, "browse")
	if !ok {
		return
	}
	e, err := p.Stat(r.Context(), rel)
	if err != nil {
		fail(w, 404, "stat_failed")
		return
	}
	send(w, 200, e)
}
func (s *Server) read(w http.ResponseWriter, r *http.Request) {
	p, rel, ok := s.scoped(w, r, "read")
	if !ok {
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		fail(w, 400, "invalid_offset")
		return
	}
	length, err := strconv.ParseInt(r.URL.Query().Get("length"), 10, 64)
	if err != nil || length < 0 || length > ChunkSize {
		fail(w, 400, "invalid_length")
		return
	}
	if strings.HasSuffix(r.URL.Path, "/preview") && length > 64<<10 {
		fail(w, 400, "preview_limit_exceeded")
		return
	}
	f, err := p.OpenRead(r.Context(), rel)
	if err != nil {
		fail(w, 404, "read_failed")
		return
	}
	defer f.Close()
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		fail(w, 400, "seek_failed")
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, length))
	if err != nil {
		fail(w, 409, "file_changed")
		return
	}
	if s.Store.Authorized(peerID(r), p.ID(), "read", int64(len(data))) != nil {
		fail(w, 403, "read_quota_or_grant_denied")
		return
	}
	if s.Store.Audit(peerID(r), "read", p.ID()+":"+rel) != nil {
		fail(w, 500, "audit_unavailable")
		return
	}
	h := xxhash.New()
	h.Write(data)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Chunk-XXH64", hex.EncodeToString(h.Sum(nil)))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Covey-Version", "1")
	_, _ = w.Write(data)
}
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	p, rel, ok := s.scoped(w, r, "read")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	m, err := files.Manifest(ctx, p, rel, func(n int64) error { return s.Store.Authorized(peerID(r), p.ID(), "read", n) }, r.URL.Query()["exclude"]...)
	if err != nil {
		fail(w, 409, "manifest_failed_or_changed")
		return
	}
	if s.Store.Audit(peerID(r), "manifest", p.ID()+":"+rel) != nil {
		fail(w, 500, "audit_unavailable")
		return
	}
	send(w, 200, m)
}
func (s *Server) tar(w http.ResponseWriter, r *http.Request) {
	p, rel, ok := s.scoped(w, r, "read")
	if !ok {
		return
	}
	excludes, err := files.ValidateExclusions(r.URL.Query()["exclude"])
	if err != nil {
		fail(w, 400, "invalid_exclusion")
		return
	}
	codec := r.URL.Query().Get("codec")
	if codec == "" || codec == "adaptive" {
		codec = "gzip"
	}
	if codec != "gzip" && codec != "none" {
		fail(w, 400, "unsupported_codec")
		return
	}
	if s.Store.Audit(peerID(r), "tar", p.ID()+":"+rel) != nil {
		fail(w, 500, "audit_unavailable")
		return
	}
	output := beginStreamDownload(w)
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Archive-Codec", codec)
	w.Header().Set("X-Covey-Version", "1")
	w.WriteHeader(200)
	_ = transfer.WriteTar(r.Context(), p, rel, codec, output, func(n int64) error {
		return s.Store.Authorized(peerID(r), p.ID(), "read", n)
	}, excludes...)
}
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	p, rel, ok := s.scoped(w, r, "read")
	if !ok {
		return
	}
	offset := int64(0)
	if raw := r.URL.Query().Get("offset"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			fail(w, 400, "invalid_offset")
			return
		}
		offset = v
	}
	meta, err := p.Stat(r.Context(), rel)
	if err != nil || meta.Kind != "file" {
		fail(w, 404, "read_failed")
		return
	}
	if offset > meta.Size {
		fail(w, 409, "offset_past_eof")
		return
	}
	remain := meta.Size - offset
	f, err := p.OpenRead(r.Context(), rel)
	if err != nil {
		fail(w, 404, "read_failed")
		return
	}
	defer f.Close()
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		fail(w, 400, "seek_failed")
		return
	}
	// Reserve the first window before sending headers so a denied request can
	// still return 403. Charge later windows as the stream advances.
	window := min(remain, int64(transfer.ChunkSize))
	if s.Store.Authorized(peerID(r), p.ID(), "read", window) != nil {
		fail(w, 403, "read_quota_or_grant_denied")
		return
	}
	if s.Store.Audit(peerID(r), "stream", p.ID()+":"+rel) != nil {
		fail(w, 500, "audit_unavailable")
		return
	}
	output := beginStreamDownload(w)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(remain, 10))
	w.Header().Set("X-Covey-Version", "1")
	w.WriteHeader(200)
	buf := make([]byte, window)
	for remain > 0 {
		if r.Context().Err() != nil {
			return
		}
		n, readErr := io.ReadFull(f, buf[:window])
		if _, err := output.Write(buf[:n]); err != nil || readErr != nil {
			return
		}
		remain -= int64(n)
		window = min(remain, int64(len(buf)))
		if window > 0 && s.Store.Authorized(peerID(r), p.ID(), "read", window) != nil {
			return
		}
	}
}

func init() {
	programParts["files"] = programPart{
		modules: func(s *Server) []features.Module {
			out := []features.Module{&remoteFiles{s: s}}
			if s.TermuxFiles {
				out = append(out, &termuxFiles{s: s})
			}
			if s.SharedFiles != nil {
				out = append(out, &shareFile{s: s})
			}
			return out
		},
	}
}
