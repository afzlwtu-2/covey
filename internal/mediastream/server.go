// Loopback HTTP server for streamed peer files: token-checked URLs, standard Range responses, status, keep and forget.
package mediastream

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/filesproviders"
)

// MaxOpenFiles bounds the files one server caches at a time; idle ones close first.
const MaxOpenFiles = 8

// Options configures a Server.
type Options struct {
	Source     Source
	Token      string // random secret every URL carries; NewToken makes one
	CacheDir   string // private directory for the sparse caches
	KeepDir    string // where "keep whole file" saves
	ReadAhead  int64
	CacheLimit int64
}

// Server serves one paired device's files to this device's own players.
type Server struct {
	opt    Options
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	files    map[[2]string]*file
	opening  map[[2]string]chan struct{}
	inflight int
	last     time.Time
	seq      int
}

// NewToken returns a random URL secret.
func NewToken() string {
	raw := make([]byte, 24)
	rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// New makes a Server. CacheDir must exist and be private to this app.
func New(opt Options) (*Server, error) {
	if opt.Source == nil || len(opt.Token) < 16 || opt.CacheDir == "" {
		return nil, errors.New("media stream: source, token and cache directory required")
	}
	if opt.ReadAhead <= 0 {
		opt.ReadAhead = DefaultReadAhead
	}
	if opt.CacheLimit <= 0 {
		opt.CacheLimit = DefaultCacheLimit
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{opt: opt, ctx: ctx, cancel: cancel, files: map[[2]string]*file{}, opening: map[[2]string]chan struct{}{}, last: time.Now()}, nil
}

// Token is the URL secret.
func (s *Server) Token() string { return s.opt.Token }

// Idle reports whether no request ran for d and no file is being kept.
func (s *Server) Idle(d time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight > 0 || time.Since(s.last) < d {
		return false
	}
	for _, f := range s.files {
		if !f.idle() {
			return false
		}
	}
	return true
}

// Close stops every fetch and removes caches that were not kept.
func (s *Server) Close() {
	s.cancel()
	s.mu.Lock()
	files := s.files
	s.files = map[[2]string]*file{}
	s.mu.Unlock()
	for _, f := range files {
		f.close()
	}
}

// URL path under the token: f/<name>?root=&path= streams, status?… reports,
// keep?… (POST) saves the whole file, forget?… (POST) drops its cache.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rest, ok := s.authorized(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	s.inflight++
	s.last = time.Now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inflight--
		s.last = time.Now()
		s.mu.Unlock()
	}()
	q := r.URL.Query()
	root, rel := q.Get("root"), q.Get("path")
	switch {
	case rest == "status" && r.Method == http.MethodGet && root == "":
		s.mu.Lock()
		all := make([]Status, 0, len(s.files))
		for _, f := range s.files {
			all = append(all, f.status())
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, all)
		return
	case rest == "status", rest == "keep", rest == "forget", strings.HasPrefix(rest, "f/") || rest == "f":
	default:
		http.NotFound(w, r)
		return
	}
	if root == "" || strings.ContainsAny(root, "/\\\x00") || rel == "" || rel == "." || filesproviders.ValidPath(rel) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsafe_path"})
		return
	}
	switch {
	case rest == "forget":
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		s.mu.Lock()
		f := s.files[[2]string{root, rel}]
		delete(s.files, [2]string{root, rel})
		s.mu.Unlock()
		if f != nil {
			f.close()
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	case rest == "keep" && r.Method != http.MethodPost:
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	case rest == "status" && r.Method != http.MethodGet:
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	case rest != "keep" && rest != "status" && r.Method != http.MethodGet && r.Method != http.MethodHead:
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return
	}
	f, err := s.open(r.Context(), root, rel)
	if err != nil {
		status := http.StatusBadGateway
		var re *RemoteError
		if errors.As(err, &re) {
			status = re.Status
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	switch rest {
	case "status":
		writeJSON(w, http.StatusOK, f.status())
	case "keep":
		if s.opt.KeepDir == "" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "no save folder"})
			return
		}
		f.startKeep(s.opt.KeepDir)
		writeJSON(w, http.StatusAccepted, f.status())
	default:
		s.serveFile(w, r, f)
	}
}

// authorized checks the loopback peer and the URL token in constant time.
func (s *Server) authorized(r *http.Request) (string, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return "", false
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	token, rest, _ := strings.Cut(p, "/")
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.opt.Token)) != 1 {
		return "", false
	}
	return rest, true
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, f *file) {
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.name))); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Disposition", "inline; filename*=UTF-8''"+escapeName(f.name))
	rd := &reader{f: f, ctx: r.Context()}
	defer f.dropReader(rd)
	// Fetch the first block before any header goes out, so a peer refusal
	// (for example browse-only access) reaches the player as a status code
	// instead of a 206 that breaks off.
	if start := firstOffset(r.Header.Get("Range"), f.size); r.Method == http.MethodGet && start < f.size {
		if err := f.waitBlock(r.Context(), rd, int(start/BlockSize)); err != nil {
			status := http.StatusBadGateway
			var re *RemoteError
			if errors.As(err, &re) {
				status = re.Status
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
	}
	http.ServeContent(w, r, "", f.modified, rd)
}

// firstOffset is where a Range header's first range starts (0 without one,
// or when http.ServeContent will reject it anyway).
func firstOffset(header string, size int64) int64 {
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok {
		return 0
	}
	first, _, _ := strings.Cut(spec, ",")
	from, to, ok := strings.Cut(strings.TrimSpace(first), "-")
	if !ok {
		return 0
	}
	if from == "" {
		n, err := strconv.ParseInt(to, 10, 64)
		if err != nil || n <= 0 {
			return 0
		}
		return max(size-n, 0)
	}
	n, err := strconv.ParseInt(from, 10, 64)
	if err != nil || n < 0 || n >= size {
		return 0
	}
	return n
}

// open returns the cached file for root/rel, statting the peer the first time.
func (s *Server) open(ctx context.Context, root, rel string) (*file, error) {
	key := [2]string{root, rel}
	for {
		s.mu.Lock()
		if f := s.files[key]; f != nil {
			s.mu.Unlock()
			return f, nil
		}
		if wait := s.opening[key]; wait != nil {
			s.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		s.opening[key] = done
		s.seq++
		seq := s.seq
		s.mu.Unlock()
		f, err := s.create(ctx, root, rel, seq)
		s.mu.Lock()
		delete(s.opening, key)
		close(done)
		if err == nil {
			s.files[key] = f
			s.trimLocked(key)
		}
		s.mu.Unlock()
		return f, err
	}
}

func (s *Server) create(ctx context.Context, root, rel string, seq int) (*file, error) {
	if s.ctx.Err() != nil {
		return nil, errors.New("stream closed")
	}
	entry, err := s.opt.Source.Stat(ctx, root, rel)
	if err != nil {
		return nil, err
	}
	if entry.Kind != "file" {
		return nil, &RemoteError{Status: http.StatusBadRequest, Message: "select a regular file"}
	}
	if entry.Name == "" {
		entry.Name = filepath.Base(rel)
	}
	raw := make([]byte, 6)
	rand.Read(raw)
	cache := filepath.Join(s.opt.CacheDir, fmt.Sprintf("%d-%s.part", seq, hex.EncodeToString(raw)))
	return newFile(s.ctx, s.opt.Source, entry, root, rel, cache, s.opt.ReadAhead, s.opt.CacheLimit)
}

// trimLocked closes the least recently used idle files beyond MaxOpenFiles.
func (s *Server) trimLocked(keep [2]string) {
	for len(s.files) > MaxOpenFiles {
		var oldest [2]string
		var at time.Time
		for k, f := range s.files {
			if k == keep || !f.idle() {
				continue
			}
			f.mu.Lock()
			used := f.lastUse
			f.mu.Unlock()
			if at.IsZero() || used.Before(at) {
				oldest, at = k, used
			}
		}
		if at.IsZero() {
			return
		}
		f := s.files[oldest]
		delete(s.files, oldest)
		go f.close()
	}
}

// RemoteError is a refusal or failure the peer reported with an HTTP status.
type RemoteError struct {
	Status  int
	Message string
}

func (e *RemoteError) Error() string { return e.Message }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func escapeName(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// PrepareCacheDir makes a private cache directory under base for one server
// and removes directories that crashed servers left behind. The returned
// release function unlocks and deletes it.
func PrepareCacheDir(base string) (string, func(), error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", nil, err
	}
	if entries, err := os.ReadDir(base); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				removeIfUnlocked(filepath.Join(base, e.Name()))
			}
		}
	}
	dir, err := os.MkdirTemp(base, "s-")
	if err != nil {
		return "", nil, err
	}
	unlock, err := lockDir(dir)
	if err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, func() {
		os.RemoveAll(dir)
		unlock()
	}, nil
}
