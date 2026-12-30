// Shows the pages of plugins in a browser of this device: one loopback address for each plugin that only a browser opened from Covey can use.
package main

import (
	"covey/internal/fileutil"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pageOpenPath  = "/.covey/open"
	pageOpenValid = time.Minute
)

type pluginPages struct {
	host *programHost
	mu   sync.Mutex
	list map[string]*pluginPage
}

type pluginPage struct {
	id, addr, session string
	server            *http.Server

	mu    sync.Mutex
	opens map[string]time.Time // one-time tokens of links Covey gave out
}

func newPluginPages(h *programHost) *pluginPages {
	return &pluginPages{host: h, list: map[string]*pluginPage{}}
}

// keep closes the pages of plugins that are gone.
func (s *pluginPages) keep(wanted map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.list {
		if !wanted[id] {
			_ = p.server.Close()
			delete(s.list, id)
		}
	}
}

// open gives an address that signs one browser in to the plugin's page.
func (s *pluginPages) open(id string) (string, error) {
	e, _, err := installedPlugin(s.host.env.state, id)
	if err != nil {
		return "", err
	}
	if !e.Page {
		return "", fmt.Errorf("%s has no page", e.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.list[id]
	if p == nil {
		if p, err = s.serve(id); err != nil {
			return "", err
		}
		s.list[id] = p
	}
	token := rand.Text()
	p.mu.Lock()
	defer p.mu.Unlock()
	for t, until := range p.opens {
		if time.Now().After(until) {
			delete(p.opens, t)
		}
	}
	p.opens[token] = time.Now().Add(pageOpenValid)
	return "http://" + p.addr + pageOpenPath + "?token=" + token, nil
}

// serve listens on the port the plugin had before, so the browser finds what the page saved.
func (s *pluginPages) serve(id string) (*pluginPage, error) {
	file := filepath.Join(s.host.env.state, "programs", "pages.json")
	ports := map[string]int{}
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &ports)
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(ports[id])))
	if err != nil {
		if ln, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
			return nil, err
		}
	}
	if port := ln.Addr().(*net.TCPAddr).Port; ports[id] != port {
		ports[id] = port
		raw, _ := json.Marshal(ports)
		_ = fileutil.WriteAtomicSyncDir(file, raw, 0o600)
	}
	p := &pluginPage{id: id, addr: ln.Addr().String(), session: rand.Text(), opens: map[string]time.Time{}}
	proxy := &httputil.ReverseProxy{
		Transport: s.host.Transport(id),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", id
			r.Out.Host = r.In.Host
			// The sign-in stays between the browser and Covey.
			r.Out.Header.Del("Cookie")
			for _, c := range r.In.Cookies() {
				if !strings.HasPrefix(c.Name, "covey_page_") {
					r.Out.AddCookie(c)
				}
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, "This plugin does not answer: "+err.Error(), http.StatusBadGateway)
		},
	}
	p.server = &http.Server{Handler: p.guard(proxy), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.server.Serve(ln) }()
	go func() { <-s.host.ctx.Done(); _ = p.server.Close() }()
	return p, nil
}

// guard lets only a browser in that was opened from Covey, and only for requests of the page
// itself: other pages, also on this device, cannot reach it.
func (p *pluginPage) guard(next http.Handler) http.Handler {
	cookie := "covey_page_" + p.id
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		site := r.Header.Get("Sec-Fetch-Site")
		origin := r.Header.Get("Origin")
		if r.Host != p.addr || origin != "" && origin != "http://"+p.addr {
			http.Error(w, "This address belongs to a plugin of Covey.", http.StatusForbidden)
			return
		}
		if r.URL.Path == pageOpenPath {
			if err := p.redeem(r.URL.Query().Get("token")); err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookie, Value: p.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		c, err := r.Cookie(cookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(p.session)) != 1 || site == "same-site" || site == "cross-site" {
			http.Error(w, "Open this page from Covey again.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (p *pluginPage) redeem(token string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.opens[token]
	delete(p.opens, token)
	if !ok || time.Now().After(until) {
		return errors.New("This link was used or is too old. Open the page from Covey again.")
	}
	return nil
}
