package publicshare

import (
	"archive/zip"
	gwsocket "covey/internal/netgw/socket"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// HTTPHandler serves /s/<token>/... for active HTTP shares.
func (s *Server) HTTPHandler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

// ConnContext rejects peers outside the admitted ranges before any request is parsed.
func (s *Server) admitListener(ln net.Listener) net.Listener {
	return &admitListener{Listener: ln, server: s}
}

type admitListener struct {
	net.Listener
	server *Server
}

func (l *admitListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.server.admit(remoteAddr(conn.RemoteAddr())) {
			return conn, nil
		}
		conn.Close()
	}
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "This share is read-only.", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/favicon.ico" {
		if r.URL.Path == "/favicon.ico" {
			http.NotFound(w, r)
			return
		}
		s.page(w, http.StatusOK, "Covey", "Type the share code after this address, for example "+r.Host+"/k7m3pq", nil)
		return
	}
	peer := remoteAddr(stringAddr(r.RemoteAddr))
	var (
		share          *Share
		token, virtual string
		hasSlash       bool
		prefix         string
	)
	if rest, ok := strings.CutPrefix(r.URL.Path, "/s/"); ok {
		token, virtual, hasSlash = strings.Cut(rest, "/")
		share, prefix = s.byToken(token), "/s/"+token
	} else {
		// A short code is the first path segment. Unknown well-formed codes
		// count as failures so that guessing is limited like passwords;
		// other paths, such as icons browsers probe for, just do not exist.
		token, virtual, hasSlash = strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if ValidCode(strings.ToLower(token)) {
			if s.limits.blocked(peer, s.now()) {
				h.Set("Retry-After", "60")
				http.Error(w, "Too many failed attempts. Try again in a minute.", http.StatusTooManyRequests)
				return
			}
			share, prefix = s.byCode(token), "/"+strings.ToLower(token)
			if share == nil {
				s.limits.fail(peer, s.now())
			}
		}
	}
	if share == nil {
		s.page(w, http.StatusNotFound, "Share not found", "This link is not active. Check the code; the share may have expired or been stopped.", nil)
		return
	}
	if share.Password != "" {
		if s.limits.blocked(peer, s.now()) {
			h.Set("Retry-After", "60")
			http.Error(w, "Too many failed attempts. Try again in a minute.", http.StatusTooManyRequests)
			return
		}
		_, password, ok := r.BasicAuth()
		if !ok || !share.CheckPassword(password) {
			if ok {
				s.limits.fail(peer, s.now())
			}
			h.Set("WWW-Authenticate", `Basic realm="Covey share", charset="UTF-8"`)
			http.Error(w, "This share needs its password. Any user name is accepted.", http.StatusUnauthorized)
			return
		}
	}
	if !hasSlash || !strings.HasPrefix(r.URL.Path, prefix+"/") {
		http.Redirect(w, r, prefix+"/"+escapePath(virtual), http.StatusMovedPermanently)
		return
	}
	rel, err := clean(virtual)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	fsys, err := openShareFS(share)
	if err != nil {
		s.page(w, http.StatusNotFound, "Share unavailable", "The shared item is no longer available on this device.", nil)
		return
	}
	defer fsys.Close()
	info, err := fsys.Stat(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := prefix + "/"
	if info.IsDir() {
		if !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
			return
		}
		if r.URL.Query().Has("zip") {
			s.serveZip(w, r, share, fsys, rel)
			return
		}
		s.listing(w, share, fsys, base, rel)
		return
	}
	s.serveFile(w, r, share, fsys, rel)
}

func stringAddr(s string) net.Addr {
	addr, err := gwsocket.ResolveTCPAddr("tcp", s)
	if err != nil {
		return &net.TCPAddr{}
	}
	return addr
}

var inlineSafe = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
	"video/mp4": true, "video/webm": true, "audio/mpeg": true, "audio/ogg": true, "audio/flac": true,
	"audio/wav": true, "audio/mp4": true, "application/pdf": true, "text/plain": true,
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, share *Share, fsys *shareFS, rel string) {
	file, info, err := fsys.OpenFile(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	name := path.Base(rel)
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if contentType == "" || !inlineSafe[mediaType] {
		contentType, mediaType = "application/octet-stream", "application/octet-stream"
	}
	disposition := "attachment"
	if contentType != "application/octet-stream" && !r.URL.Query().Has("download") {
		disposition = "inline"
	}
	if strings.HasPrefix(mediaType, "text/") {
		contentType = mediaType + "; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", disposition+"; filename*=UTF-8''"+url.PathEscape(name))
	if mediaType != "application/pdf" {
		// Chromium's PDF viewer refuses sandboxed documents; PDF stays non-scriptable there.
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'")
	}
	if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
		s.recordDownload(share.ID)
	}
	http.ServeContent(w, r, "", info.ModTime(), file)
}

func (s *Server) serveZip(w http.ResponseWriter, r *http.Request, share *Share, fsys *shareFS, rel string) {
	name := share.Name
	if rel != "." {
		name = path.Base(rel)
	}
	name = strings.TrimSuffix(name, ".zip") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	if r.Method == http.MethodHead {
		return
	}
	s.recordDownload(share.ID)
	archive := zip.NewWriter(w)
	prefix := ""
	if rel != "." {
		prefix = rel + "/"
	}
	err := fsys.Walk(rel, func(p string, info fs.FileInfo) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		file, _, err := fsys.OpenFile(p)
		if err != nil {
			return nil
		}
		defer file.Close()
		header := &zip.FileHeader{Name: strings.TrimPrefix(p, prefix), Method: zip.Store, Modified: info.ModTime()}
		header.SetMode(0o644)
		out, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, file)
		return err
	})
	if err == nil {
		archive.Close()
	}
}

type listingRow struct {
	Name, Href, Size, Modified string
	Dir                        bool
}

type crumb struct{ Name, Href string }

func (s *Server) listing(w http.ResponseWriter, share *Share, fsys *shareFS, base, rel string) {
	entries, err := fsys.ReadDir(rel)
	if err != nil {
		s.page(w, http.StatusNotFound, "Folder unavailable", "This folder could not be read.", nil)
		return
	}
	prefix := base
	if rel != "." {
		prefix += escapePath(rel) + "/"
	}
	rows := make([]listingRow, 0, len(entries))
	for _, e := range entries {
		row := listingRow{Name: e.Name(), Href: prefix + url.PathEscape(e.Name()), Dir: e.IsDir(), Modified: e.ModTime().Format("2006-01-02 15:04")}
		if e.IsDir() {
			row.Href += "/"
			row.Size = "Folder"
		} else {
			row.Size = humanSize(e.Size())
		}
		rows = append(rows, row)
	}
	crumbs := []crumb{{Name: share.Name, Href: base}}
	if rel != "." && share.Kind == "directory" {
		acc := base
		for _, part := range strings.Split(rel, "/") {
			acc += url.PathEscape(part) + "/"
			crumbs = append(crumbs, crumb{Name: part, Href: acc})
		}
	}
	data := map[string]any{"Rows": rows, "Crumbs": crumbs, "Zip": prefix + "?zip", "Single": share.Kind == "file"}
	s.page(w, http.StatusOK, share.Name, "", data)
}

func escapePath(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · Covey</title>
<style>
:root{--ink:#1b1e14;--paper:#f7f3dd;--sage:#e6e6c7;--olive:#4e5c1f;--gold:#e5b93c}
*{box-sizing:border-box}body{margin:0;font:15px/1.45 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;background:var(--sage);color:var(--ink)}
main{max-width:880px;margin:0 auto;padding:20px 14px 40px}
.card{background:var(--paper);border:2px solid var(--ink);border-radius:18px;padding:18px;box-shadow:4px 4px 0 var(--ink)}
h1{font-size:1.3rem;margin:0 0 6px;word-break:break-word}.brand{font-weight:700;color:var(--olive);letter-spacing:.04em;font-size:.8rem;text-transform:uppercase;margin-bottom:10px}
nav a{color:var(--olive)}nav{margin-bottom:12px;word-break:break-word}
table{width:100%;border-collapse:collapse}td{padding:9px 6px;border-top:1px solid #c9c7a6;vertical-align:middle}
td.n{word-break:break-word}td.s,td.m{white-space:nowrap;color:#4b503a;font-size:.88rem;text-align:right}
a.e{color:var(--ink);text-decoration:none;font-weight:600}a.e:hover{text-decoration:underline}
.btn{display:inline-block;background:var(--olive);color:var(--paper);border:2px solid var(--ink);border-radius:14px;padding:8px 14px;text-decoration:none;font-weight:600;margin:4px 0 12px}
.icon{display:inline-block;width:1.4em}
@media (max-width:560px){td.m{display:none}}
</style></head><body><main><div class="card">
<div class="brand">Covey share</div>
<h1>{{.Title}}</h1>
{{if .Message}}<p>{{.Message}}</p>{{end}}
{{with .Data}}
{{if not .Single}}<nav>{{range $i, $c := .Crumbs}}{{if $i}} / {{end}}<a href="{{$c.Href}}">{{$c.Name}}</a>{{end}}</nav>{{end}}
{{if .Single}}{{range .Rows}}<a class="btn" href="{{.Href}}?download">Download {{.Name}}</a>{{end}}{{else}}<a class="btn" href="{{.Zip}}">Download all (.zip)</a>{{end}}
<table>{{range .Rows}}<tr><td class="n"><span class="icon">{{if .Dir}}📁{{else}}📄{{end}}</span><a class="e" href="{{.Href}}">{{.Name}}</a></td><td class="s">{{.Size}}</td><td class="m">{{.Modified}}</td></tr>{{else}}<tr><td>This folder is empty.</td></tr>{{end}}</table>
{{end}}
</div></main></body></html>`))

func (s *Server) page(w http.ResponseWriter, status int, title, message string, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'")
	w.WriteHeader(status)
	var payload any
	if data != nil {
		payload = data
	}
	_ = pageTemplate.Execute(w, map[string]any{"Title": title, "Message": message, "Data": payload})
}

func newHTTPServer(s *Server) *http.Server {
	return &http.Server{
		Handler:           s.HTTPHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
}
