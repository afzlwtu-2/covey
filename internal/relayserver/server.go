// The relay server inside covey-core: WebSocket accept, hello authentication, presence, parked connections, stream splicing, policy storage and push wakes, wire-compatible with the Rust covey-relay it replaces.
package relayserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	defaultPing      = 15 * time.Second
	helloWait        = 10 * time.Second
	acceptWait       = 8 * time.Second
	parkHandover     = 2 * time.Second
	parkFresh        = 20 * time.Second
	maxParked        = 4
	maxStreams       = 128
	maxMessage       = 1 << 20
	failWindow       = time.Minute
	failLimit        = 30
	nonceTTLMS       = 5 * 60_000
	maxConnections   = 8192
	writeTimeout     = 10 * time.Second
	acceptHandOverMS = 5 * time.Second
)

// Config describes one relay.
type Config struct {
	Name     string
	Fleets   []string
	StateDir string
	// PushGateway (host:port of `covey-core push-gateway`) and PushClient (the Firebase
	// client options handed to devices) turn on wakes for dozing devices; both or neither.
	PushGateway string
	PushClient  json.RawMessage
	// PingEvery is the keepalive interval (default 15 s); a connection that does not
	// answer for about three intervals is closed.
	PingEvery time.Duration
	Version   string
	Logf      func(format string, args ...any)
}

type devKey struct{ fleet, id string }

type controlRef struct {
	seq uint64
	out chan string
	c   *conn
}

type parked struct {
	seq  uint64
	c    *conn
	give chan chan *conn
	gone chan struct{}
}

type device struct {
	control *controlRef
	parked  []*parked
	streams int
}

type pending struct {
	fleet, target, from string
	ch                  chan *conn
}

type failCount struct {
	start time.Time
	n     int
}

// Server is one relay. It is an http.Handler for Path.
type Server struct {
	cfg    Config
	fleets map[string]bool
	ping   time.Duration
	slots  chan struct{}

	mu        sync.Mutex
	policies  map[string]*Policy
	ownerKeys map[string]map[string]ed25519.PublicKey
	devices   map[devKey]*device
	pending   map[string]*pending
	nonces    map[string]int64
	fails     map[string]*failCount
	seq       uint64
	tokens    map[string]map[string]string
	limits    wakeLimits
	live      map[*conn]struct{}
}

// New creates a relay and loads its saved policies and push tokens.
func New(cfg Config) (*Server, error) {
	if cfg.Name == "" || len(cfg.Name) > 32 || len(cfg.Fleets) == 0 {
		return nil, errors.New("a relay needs a name (at most 32 characters) and at least one fleet")
	}
	if (cfg.PushGateway == "") != (len(cfg.PushClient) == 0) {
		return nil, errors.New("push needs both the gateway and the client options")
	}
	s := &Server{cfg: cfg, fleets: map[string]bool{}, ping: cfg.PingEvery, slots: make(chan struct{}, maxConnections),
		policies: map[string]*Policy{}, ownerKeys: map[string]map[string]ed25519.PublicKey{}, devices: map[devKey]*device{},
		pending: map[string]*pending{}, nonces: map[string]int64{}, fails: map[string]*failCount{}, tokens: map[string]map[string]string{},
		live: map[*conn]struct{}{}}
	if s.ping <= 0 {
		s.ping = defaultPing
	}
	if s.cfg.Logf == nil {
		s.cfg.Logf = log.Printf
	}
	for _, f := range cfg.Fleets {
		if !IsDeviceID(f) {
			return nil, fmt.Errorf("fleet %q is not a 64-character lowercase hex device ID", f)
		}
		s.fleets[f] = true
	}
	if cfg.StateDir != "" {
		if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
			return nil, err
		}
	}
	s.loadPolicies()
	s.loadTokens()
	return s, nil
}

func (s *Server) logf(format string, args ...any) { s.cfg.Logf(format, args...) }

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func nowMS() int64 { return time.Now().UnixMilli() }

func randomHex16() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ---- persistence ----

type savedPolicy struct {
	Doc string `json:"doc"`
	Sig string `json:"sig"`
	Key string `json:"key"`
}

func (s *Server) statePath(name string) string {
	if s.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.StateDir, name)
}

func writePrivate(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Server) loadPolicies() {
	for fleet := range s.fleets {
		path := s.statePath("policy-" + fleet + ".json")
		if path == "" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var sp savedPolicy
		doc, derr := []byte(nil), json.Unmarshal(raw, &sp)
		if derr == nil {
			doc, derr = base64.StdEncoding.DecodeString(sp.Doc)
		}
		key, ok := hexN(sp.Key, 32)
		var p *Policy
		if derr == nil && ok {
			p, derr = verifyPolicy(doc, sp.Sig, key, fleet)
		}
		if derr != nil || !ok {
			s.logf("ignoring invalid saved policy path=%s", path)
			continue
		}
		s.logf("loaded policy fleet=%s epoch=%d", short(fleet), p.Epoch)
		s.noteOwnerKeyLocked(fleet, DeviceID(key), key)
		s.policies[fleet] = p
	}
}

func (s *Server) loadTokens() {
	for fleet := range s.fleets {
		path := s.statePath("push-" + fleet + ".json")
		if path == "" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var saved map[string]string
		if json.Unmarshal(raw, &saved) != nil {
			continue
		}
		p := s.policies[fleet]
		kept := map[string]string{}
		for id, t := range saved {
			if IsDeviceID(id) && validToken(t) && p != nil && p.member(id) {
				kept[id] = t
			}
		}
		s.tokens[fleet] = kept
	}
}

func (s *Server) saveTokens(fleet string, tokens map[string]string) {
	path := s.statePath("push-" + fleet + ".json")
	if path == "" {
		return
	}
	data, _ := json.Marshal(tokens)
	if err := writePrivate(path, data); err != nil {
		s.logf("could not persist push tokens: %v", err)
	}
}

// setToken records (or with an empty token, forgets) a device's push token.
func (s *Server) setToken(fleet, id, token string) {
	s.mu.Lock()
	m := s.tokens[fleet]
	if m == nil {
		m = map[string]string{}
		s.tokens[fleet] = m
	}
	changed := false
	if token == "" {
		_, changed = m[id]
		delete(m, id)
	} else if m[id] != token {
		m[id] = token
		changed = true
	}
	var snapshot map[string]string
	if changed {
		snapshot = make(map[string]string, len(m))
		for k, v := range m {
			snapshot[k] = v
		}
	}
	s.mu.Unlock()
	if changed {
		s.saveTokens(fleet, snapshot)
	}
}

func (s *Server) tokenOf(fleet, id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[fleet][id]
}

// ---- state ----

func (s *Server) policy(fleet string) *Policy {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.policies[fleet]; p != nil {
		return p
	}
	return emptyPolicy(fleet)
}

func (s *Server) fail(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.fails[ip]
	if f == nil || time.Since(f.start) > failWindow {
		f = &failCount{start: time.Now()}
		s.fails[ip] = f
	}
	f.n++
}

func (s *Server) throttled(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.fails) > 10_000 {
		for k, f := range s.fails {
			if time.Since(f.start) > failWindow {
				delete(s.fails, k)
			}
		}
	}
	f := s.fails[ip]
	return f != nil && time.Since(f.start) <= failWindow && f.n >= failLimit
}

// freshNonce records a nonce; false if it was already used.
func (s *Server) freshNonce(key, nonce string, now int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.nonces) > 50_000 {
		for k, t := range s.nonces {
			if now-t > nonceTTLMS {
				delete(s.nonces, k)
			}
		}
	}
	k := key + ":" + nonce
	if t, ok := s.nonces[k]; ok && now-t <= nonceTTLMS {
		return false
	}
	s.nonces[k] = now
	return true
}

func (s *Server) dev(k devKey) *device {
	d := s.devices[k]
	if d == nil {
		d = &device{}
		s.devices[k] = d
	}
	return d
}

func (s *Server) dropIfIdle(k devKey) {
	if d := s.devices[k]; d != nil && d.control == nil && len(d.parked) == 0 && d.streams == 0 {
		delete(s.devices, k)
	}
}

func (s *Server) setControl(fleet, id string, c *conn, out chan string) uint64 {
	s.mu.Lock()
	s.seq++
	d := s.dev(devKey{fleet, id})
	old := d.control
	d.control = &controlRef{seq: s.seq, out: out, c: c}
	seq := s.seq
	s.mu.Unlock()
	if old != nil {
		// A new control connection replaces the old one.
		old.c.close()
	}
	return seq
}

func (s *Server) clearControl(fleet, id string, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := devKey{fleet, id}
	if d := s.devices[k]; d != nil {
		if d.control != nil && d.control.seq == seq {
			d.control = nil
		}
		s.dropIfIdle(k)
	}
}

func closed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (p *parked) fresh() bool {
	return !closed(p.gone) && time.Since(p.c.lastAlive()) < parkFresh
}

func (s *Server) addParked(fleet, id string, p *parked) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	p.seq = s.seq
	d := s.dev(devKey{fleet, id})
	kept := d.parked[:0]
	for _, q := range d.parked {
		if !closed(q.gone) {
			kept = append(kept, q)
		}
	}
	d.parked = kept
	if len(d.parked) >= maxParked {
		s.dropIfIdle(devKey{fleet, id})
		return false
	}
	d.parked = append(d.parked, p)
	return true
}

func (s *Server) removeParked(fleet, id string, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := devKey{fleet, id}
	if d := s.devices[k]; d != nil {
		kept := d.parked[:0]
		for _, q := range d.parked {
			if q.seq != seq {
				kept = append(kept, q)
			}
		}
		d.parked = kept
		s.dropIfIdle(k)
	}
}

// popParked returns the newest fresh parked connection: the most recently opened one is the
// most likely alive.
func (s *Server) popParked(fleet, id string) *parked {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.devices[devKey{fleet, id}]
	if d == nil {
		return nil
	}
	for len(d.parked) > 0 {
		p := d.parked[len(d.parked)-1]
		d.parked = d.parked[:len(d.parked)-1]
		if p.fresh() {
			return p
		}
	}
	return nil
}

func (s *Server) controlOf(fleet, id string) chan string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.devices[devKey{fleet, id}]; d != nil && d.control != nil {
		return d.control.out
	}
	return nil
}

// reachable: the device has a control or a fresh parked connection here.
func (s *Server) reachable(fleet, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.devices[devKey{fleet, id}]
	if d == nil {
		return false
	}
	if d.control != nil {
		return true
	}
	for _, p := range d.parked {
		if p.fresh() {
			return true
		}
	}
	return false
}

func (s *Server) online(fleet string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k, d := range s.devices {
		if k.fleet == fleet && (d.control != nil || len(d.parked) > 0) {
			out = append(out, k.id)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) streamGuard(fleet string, ids [2]string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if s.dev(devKey{fleet, id}).streams >= maxStreams {
			return nil, false
		}
	}
	for _, id := range ids {
		s.devices[devKey{fleet, id}].streams++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, id := range ids {
				k := devKey{fleet, id}
				if d := s.devices[k]; d != nil {
					if d.streams > 0 {
						d.streams--
					}
					s.dropIfIdle(k)
				}
			}
		})
	}, true
}

func (s *Server) noteOwnerKeyLocked(fleet, id string, key ed25519.PublicKey) {
	m := s.ownerKeys[fleet]
	if m == nil {
		m = map[string]ed25519.PublicKey{}
		s.ownerKeys[fleet] = m
	}
	m[id] = key
}

func (s *Server) grantOK(fleet string, h *Hello, now int64) bool {
	if h.Grant == "" {
		return false
	}
	s.mu.Lock()
	keys := make([]ed25519.PublicKey, 0, len(s.ownerKeys[fleet]))
	for _, k := range s.ownerKeys[fleet] {
		keys = append(keys, k)
	}
	s.mu.Unlock()
	for _, k := range keys {
		if verifyGrant(h.Grant, h.GrantSig, k, fleet, now) {
			return true
		}
	}
	return false
}

// storePolicy verifies and installs a policy pushed by an owner; it returns the error code.
func (s *Server) storePolicy(fleet string, key ed25519.PublicKey, doc []byte, sig string) (uint64, string) {
	p, err := verifyPolicy(doc, sig, key, fleet)
	if err != nil {
		return 0, "policy"
	}
	var toClose []*conn
	var forgot map[string]string
	s.mu.Lock()
	cur := s.policies[fleet]
	// Only an owner under the policy now in force may replace it. A policy that names no
	// owners would drop the others, so it cannot replace one that does.
	if !mayReplace(cur, fleet, DeviceID(key)) || (cur != nil && len(cur.Owners) > 0 && len(p.Owners) == 0) {
		s.mu.Unlock()
		return 0, "policy"
	}
	if cur != nil && cur.Epoch >= p.Epoch {
		s.mu.Unlock()
		return 0, "stale"
	}
	// Devices removed from the policy lose their connections at once, and cannot be woken.
	for k, d := range s.devices {
		if k.fleet == fleet && !p.member(k.id) {
			if d.control != nil {
				toClose = append(toClose, d.control.c)
				d.control = nil
			}
			for _, q := range d.parked {
				toClose = append(toClose, q.c)
			}
			d.parked = nil
		}
	}
	if m := s.tokens[fleet]; m != nil {
		before := len(m)
		for id := range m {
			if !p.member(id) {
				delete(m, id)
			}
		}
		if len(m) != before {
			forgot = make(map[string]string, len(m))
			for k, v := range m {
				forgot[k] = v
			}
		}
	}
	s.policies[fleet] = p
	s.noteOwnerKeyLocked(fleet, DeviceID(key), key)
	s.mu.Unlock()
	for _, c := range toClose {
		c.close()
	}
	if forgot != nil {
		s.saveTokens(fleet, forgot)
	}
	if path := s.statePath("policy-" + fleet + ".json"); path != "" {
		data, _ := json.Marshal(savedPolicy{Doc: base64.StdEncoding.EncodeToString(doc), Sig: sig, Key: hex.EncodeToString(key)})
		if err := writePrivate(path, data); err != nil {
			s.logf("could not persist policy: %v", err)
		}
	}
	return p.Epoch, ""
}

func (s *Server) addPending(stream string, p *pending) {
	s.mu.Lock()
	s.pending[stream] = p
	s.mu.Unlock()
}

// removePending reports whether the stream was still waiting (false: an accept took it).
func (s *Server) removePending(stream string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.pending[stream]
	delete(s.pending, stream)
	return ok
}

func (s *Server) takePending(stream, fleet, id string) *pending {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[stream]
	if p == nil || p.fleet != fleet || p.target != id {
		return nil
	}
	delete(s.pending, stream)
	return p
}

// ---- connections ----

type message struct {
	typ  websocket.MessageType
	data []byte
}

// conn reads its WebSocket in one goroutine (so pings are answered and pongs seen) and
// pings it; a connection that stops answering is closed.
type conn struct {
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	in     chan message
	alive  atomic.Int64
	once   sync.Once
}

func (s *Server) wrap(ws *websocket.Conn) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{ws: ws, ctx: ctx, cancel: cancel, in: make(chan message, 8)}
	c.touch()
	s.mu.Lock()
	s.live[c] = struct{}{}
	s.mu.Unlock()
	go func() {
		defer close(c.in)
		defer cancel()
		defer func() {
			s.mu.Lock()
			delete(s.live, c)
			s.mu.Unlock()
		}()
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			c.touch()
			select {
			case c.in <- message{typ, data}:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		t := time.NewTicker(s.ping)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, pc := context.WithTimeout(ctx, 2*s.ping)
				err := ws.Ping(pctx)
				pc()
				if err != nil {
					// It stopped answering: drop it at once, no close handshake.
					c.kill()
					return
				}
				c.touch()
			}
		}
	}()
	return c
}

func (c *conn) touch()               { c.alive.Store(time.Now().UnixNano()) }
func (c *conn) lastAlive() time.Time { return time.Unix(0, c.alive.Load()) }

func (c *conn) close() {
	c.once.Do(func() {
		// The reader keeps running so the close handshake completes; after 2 s the
		// connection is dropped regardless.
		go func() {
			_ = c.ws.Close(websocket.StatusNormalClosure, "")
			c.cancel()
		}()
		time.AfterFunc(2*time.Second, func() {
			c.ws.CloseNow()
			c.cancel()
		})
	})
}

// kill drops a connection that stopped answering.
func (c *conn) kill() {
	c.once.Do(func() {})
	c.ws.CloseNow()
	c.cancel()
}

func (c *conn) write(typ websocket.MessageType, b []byte) error {
	ctx, cancel := context.WithTimeout(c.ctx, writeTimeout)
	defer cancel()
	return c.ws.Write(ctx, typ, b)
}

func (c *conn) sendJSON(v any) bool {
	b, _ := json.Marshal(v)
	return c.write(websocket.MessageText, b) == nil
}

func sendJSON(ws *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	_ = ws.Write(ctx, websocket.MessageText, b)
}

func rejectWS(ws *websocket.Conn, code string) {
	sendJSON(ws, map[string]string{"t": "error", "code": code})
	closeSoon(ws)
}

func closeSoon(ws *websocket.Conn) {
	done := make(chan struct{})
	go func() { _ = ws.Close(websocket.StatusNormalClosure, ""); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		ws.CloseNow()
	}
}

func (c *conn) reject(code string) {
	c.sendJSON(map[string]string{"t": "error", "code": code})
	c.close()
}

// clientIP is the real client: the relay normally listens on loopback behind Caddy, which
// appends it to X-Forwarded-For.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			parts := strings.Split(fwd, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
				return last
			}
		}
	}
	return host
}

// Serve runs the relay on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: helloWait}
	go func() {
		<-ctx.Done()
		// Stopping drops every device at once, like the process exiting.
		_ = srv.Close()
		s.mu.Lock()
		live := make([]*conn, 0, len(s.live))
		for c := range s.live {
			live = append(live, c)
		}
		s.mu.Unlock()
		for _, c := range live {
			c.kill()
		}
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ServeHTTP accepts one relay connection.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != Path {
		http.NotFound(w, r)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	// Devices are not browsers; the hello signature is the authentication.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ip := clientIP(r)
	if s.throttled(ip) {
		rejectWS(ws, "busy")
		return
	}
	ws.SetReadLimit(maxHello)
	hctx, cancel := context.WithTimeout(context.Background(), helloWait)
	typ, first, err := ws.Read(hctx)
	cancel()
	if err != nil || typ != websocket.MessageText {
		ws.CloseNow()
		return
	}
	if string(first) == `{"t":"info"}` {
		// Public description so a device can add this relay from a host name or IP.
		fleets := make([]string, 0, len(s.fleets))
		for f := range s.fleets {
			fleets = append(fleets, f)
		}
		sort.Strings(fleets)
		sendJSON(ws, map[string]any{"t": "info", "v": 1, "name": s.cfg.Name, "fleets": fleets, "version": s.cfg.Version})
		closeSoon(ws)
		return
	}
	var h Hello
	if json.Unmarshal(first, &h) != nil {
		s.fail(ip)
		rejectWS(ws, "bad_request")
		return
	}
	now := nowMS()
	v, code := verifyHello(&h, s.cfg.Name, now)
	if code != "" {
		s.fail(ip)
		s.logf("rejected hello ip=%s code=%s", ip, code)
		rejectWS(ws, code)
		return
	}
	if !s.fleets[h.Fleet] || !s.freshNonce(h.Key, h.Nonce, now) {
		s.fail(ip)
		rejectWS(ws, "auth")
		return
	}
	fleet, id := h.Fleet, v.id
	pol := s.policy(fleet)
	guest := false
	if !pol.member(id) {
		// An invited, not yet approved device may dial only the owner with a valid pass.
		if v.role == roleDial && pol.IsOwner(h.To) && s.grantOK(fleet, &h, now) {
			guest = true
			s.logf("invited device dialing owner ip=%s device=%s", ip, short(id))
		} else {
			s.fail(ip)
			s.logf("device not in policy ip=%s device=%s", ip, short(id))
			rejectWS(ws, "not_approved")
			return
		}
	}
	if pol.IsOwner(id) {
		s.mu.Lock()
		s.noteOwnerKeyLocked(fleet, id, v.key)
		s.mu.Unlock()
	}
	ws.SetReadLimit(maxMessage)
	c := s.wrap(ws)
	defer c.close()
	switch v.role {
	case roleControl:
		s.runControl(c, fleet, id, v.key, true)
	case roleQuery:
		s.runControl(c, fleet, id, v.key, false)
	case rolePark:
		s.runPark(c, fleet, id)
	case roleDial:
		s.runDial(c, fleet, id, h.To, guest)
	case roleAccept:
		s.runAccept(c, fleet, id, h.Stream)
	}
}

// readyMessage is the control greeting; a relay with a push gateway also hands out the
// Firebase client options, so the app needs no build-time Firebase configuration.
func (s *Server) readyMessage(fleet string) map[string]any {
	p := s.policy(fleet)
	ready := map[string]any{"t": "ready", "relay": s.cfg.Name, "policy_epoch": p.Epoch, "owners": p.ownersOf()}
	if len(s.cfg.PushClient) > 0 {
		ready["push"] = s.cfg.PushClient
	}
	return ready
}

func (s *Server) runControl(c *conn, fleet, id string, key ed25519.PublicKey, listen bool) {
	out := make(chan string, 64)
	if listen {
		seq := s.setControl(fleet, id, c, out)
		defer s.clearControl(fleet, id, seq)
	}
	if !c.sendJSON(s.readyMessage(fleet)) {
		return
	}
	for {
		select {
		case m := <-out:
			if c.write(websocket.MessageText, []byte(m)) != nil {
				return
			}
		case m, ok := <-c.in:
			if !ok {
				return
			}
			if m.typ != websocket.MessageText {
				continue
			}
			if reply := s.controlMessage(fleet, id, key, m.data); reply != nil && !c.sendJSON(reply) {
				return
			}
		}
	}
}

func (s *Server) controlMessage(fleet, id string, key ed25519.PublicKey, text []byte) map[string]any {
	var v map[string]any
	if json.Unmarshal(text, &v) != nil {
		return map[string]any{"t": "error", "code": "bad_request"}
	}
	t, _ := v["t"].(string)
	str := func(k string) string { x, _ := v[k].(string); return x }
	switch {
	case t == "list":
		p := s.policy(fleet)
		peers := []map[string]string{}
		for _, other := range s.online(fleet) {
			if p.canSee(id, other) {
				peers = append(peers, map[string]string{"id": other})
			}
		}
		return map[string]any{"t": "peers", "peers": peers}
	case t == "policy_get" && s.policy(fleet).IsOwner(id):
		// Owners read the policy in force before changing it, so one owner's edit never
		// discards another's.
		p := s.policy(fleet)
		return map[string]any{"t": "policy_state", "epoch": p.Epoch, "owners": p.ownersOf(), "devices": p.Devices}
	case t == "policy" && s.policy(fleet).IsOwner(id):
		doc, err := base64.StdEncoding.DecodeString(str("doc"))
		if err != nil {
			return map[string]any{"t": "error", "code": "policy"}
		}
		epoch, code := s.storePolicy(fleet, key, doc, str("sig"))
		if code != "" {
			return map[string]any{"t": "error", "code": code}
		}
		s.logf("policy updated fleet=%s epoch=%d", short(fleet), epoch)
		return map[string]any{"t": "policy_ok", "epoch": epoch}
	case t == "push_register":
		// A device registers (or with "" clears) the token that can wake it. Only the device
		// itself can, since the connection is signed by its key.
		token := str("token")
		if token != "" && !validToken(token) {
			return map[string]any{"t": "error", "code": "bad_request"}
		}
		s.setToken(fleet, id, token)
		return map[string]any{"t": "push_ok", "wake": s.cfg.PushGateway != "" && token != ""}
	case t == "ping":
		return map[string]any{"t": "pong"}
	}
	return map[string]any{"t": "error", "code": "bad_request"}
}

func (s *Server) runPark(c *conn, fleet, id string) {
	p := &parked{c: c, give: make(chan chan *conn), gone: make(chan struct{})}
	if !s.addParked(fleet, id, p) {
		c.reject("busy")
		return
	}
	defer close(p.gone)
	defer s.removeParked(fleet, id, p.seq)
	if !c.sendJSON(map[string]string{"t": "parked"}) {
		return
	}
	for {
		select {
		case back := <-p.give:
			// Handed to a dialer, whose splice owns the socket from here.
			back <- c
			<-c.ctx.Done()
			return
		case _, ok := <-c.in:
			if !ok {
				return
			}
		}
	}
}

// wakeAndWait wakes a device that has no connection here through its push token, then waits
// for it to connect. It returns true once the device is reachable.
func (s *Server) wakeAndWait(ctx context.Context, fleet, from, to string) bool {
	if s.cfg.PushGateway == "" {
		return false
	}
	token := s.tokenOf(fleet, to)
	if token == "" {
		return false
	}
	s.mu.Lock()
	d := s.limits.decide(fleet, from, to, time.Now())
	s.mu.Unlock()
	switch d {
	case decisionLimited:
		s.logf("wake refused: daily limit to=%s", short(to))
		return false
	case decisionSend:
		switch sendWake(ctx, s.cfg.PushGateway, token, randomHex16()) {
		case sentOK:
			s.logf("wake sent from=%s to=%s", short(from), short(to))
		case sentUnregistered:
			s.logf("push token unregistered; forgotten to=%s", short(to))
			s.setToken(fleet, to, "")
			return false
		default:
			s.logf("wake failed at the push gateway to=%s", short(to))
			return false
		}
	}
	start := time.Now()
	for time.Since(start) < wakeWait {
		if s.reachable(fleet, to) {
			s.logf("woken device connected to=%s ms=%d", short(to), time.Since(start).Milliseconds())
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
	return false
}

func (s *Server) runDial(c *conn, fleet, id, to string, guest bool) {
	pol := s.policy(fleet)
	// Same answer for unknown, hidden, offline and denied targets.
	allowed := pol.canDial(id, to)
	if guest {
		r, ok := pol.rights(to)
		allowed = ok && r.Listen
	}
	if !allowed {
		c.reject("unreachable")
		return
	}
	release, ok := s.streamGuard(fleet, [2]string{id, to})
	if !ok {
		c.reject("busy")
		return
	}
	defer release()
	stream := randomHex16()
	incoming := map[string]string{"t": "incoming", "stream": stream, "from": id}
	woken := false
	var control chan string
	for control == nil {
		for p := s.popParked(fleet, to); p != nil; p = s.popParked(fleet, to) {
			back := make(chan *conn, 1)
			select {
			case p.give <- back:
			case <-p.gone:
				continue
			case <-time.After(parkHandover):
				continue
			}
			var target *conn
			select {
			case target = <-back:
			case <-time.After(parkHandover):
				continue
			}
			if !target.sendJSON(incoming) {
				target.close()
				continue
			}
			if !c.sendJSON(map[string]string{"t": "connected", "stream": stream, "via": "park"}) {
				target.close()
				return
			}
			splice(c, target)
			return
		}
		if control = s.controlOf(fleet, to); control != nil {
			break
		}
		// Nothing here: a dozing device with a push token is woken, once per dial.
		if woken || guest || !s.wakeAndWait(c.ctx, fleet, id, to) {
			c.reject("unreachable")
			return
		}
		woken = true
	}
	p := &pending{fleet: fleet, target: to, from: id, ch: make(chan *conn)}
	s.addPending(stream, p)
	b, _ := json.Marshal(incoming)
	select {
	case control <- string(b):
	default:
		s.removePending(stream)
		c.reject("unreachable")
		return
	}
	var target *conn
	select {
	case target = <-p.ch:
	case <-c.ctx.Done():
		s.removePending(stream)
		return
	case <-time.After(acceptWait):
		if s.removePending(stream) {
			c.reject("unreachable")
			return
		}
		// An accept took the stream just now: give it a moment to hand over.
		select {
		case target = <-p.ch:
		case <-time.After(parkHandover):
			c.reject("unreachable")
			return
		}
	}
	if !c.sendJSON(map[string]string{"t": "connected", "stream": stream, "via": "accept"}) {
		target.close()
		return
	}
	splice(c, target)
}

func (s *Server) runAccept(c *conn, fleet, id, stream string) {
	p := s.takePending(stream, fleet, id)
	if p == nil {
		c.reject("unreachable")
		return
	}
	if !c.sendJSON(map[string]string{"t": "incoming", "stream": stream, "from": p.from}) {
		return
	}
	select {
	case p.ch <- c:
		<-c.ctx.Done()
	case <-time.After(acceptHandOverMS):
	}
}

// splice forwards binary messages both ways until either side closes or stops answering.
func splice(a, b *conn) {
	done := make(chan struct{}, 2)
	pipe := func(from, to *conn) {
		defer func() { done <- struct{}{} }()
		for m := range from.in {
			if m.typ != websocket.MessageBinary {
				continue
			}
			if to.write(websocket.MessageBinary, m.data) != nil {
				return
			}
		}
	}
	go pipe(a, b)
	go pipe(b, a)
	<-done
	a.close()
	b.close()
	<-done
}
