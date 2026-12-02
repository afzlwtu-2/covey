// Package relay is the covey-relay transport: authenticated byte streams joined by the
// owner's relays over WebSocket/HTTPS (docs/RELAY.md). Covey's own mTLS runs inside each
// stream, so the relay cannot read or alter feature traffic.
package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"devicebridge/internal/transport"
)

const (
	ID          = "relay"
	Path        = "/.covey-relay/v1/ws"
	pingEvery   = 15 * time.Second
	pingTimeout = 10 * time.Second
	maxMessage  = 1 << 20
	// parkedPerRelay idle authenticated connections let a dial start without a handshake.
	parkedPerRelay = 2
)

// EndpointHost is the synthetic HTTP host used for agent requests carried by a relay stream.
const EndpointHost = "relay.covey:443"

var (
	ErrUnreachable = errors.New("relay: device unreachable")
	ErrNotEnabled  = errors.New("relay: not configured")
)

// Endpoint is one relay. Name is signed into every hello and must match the server's --name.
//
// URL is normally plain ws:// so the only encryption is Covey's end-to-end mTLS inside
// the stream (no TLS-in-TLS). Fallback is a wss:// URL for networks whose middleboxes
// break plain WebSocket; after a transport failure on URL the client uses Fallback first
// for fallbackHold.
type Endpoint struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Fallback string `json:"fallback,omitempty"`
}

const fallbackHold = 10 * time.Minute

// Signer proves this device's Covey identity to relays.
type Signer struct {
	key ed25519.PrivateKey
	pub ed25519.PublicKey
	ID  string
}

func NewSigner(cert tls.Certificate) (*Signer, error) {
	key, ok := cert.PrivateKey.(ed25519.PrivateKey)
	if !ok || len(cert.Certificate) == 0 {
		return nil, errors.New("relay: identity is not Ed25519")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return &Signer{key: key, pub: key.Public().(ed25519.PublicKey), ID: hex.EncodeToString(sum[:])}, nil
}

// Sign signs arbitrary bytes, used for the owner's policy document.
func (s *Signer) Sign(b []byte) string { return hex.EncodeToString(ed25519.Sign(s.key, b)) }

type hello struct {
	V      int    `json:"v"`
	Role   string `json:"role"`
	Relay  string `json:"relay"`
	Fleet  string `json:"fleet"`
	Key    string `json:"key"`
	TS     int64  `json:"ts"`
	Nonce  string `json:"nonce"`
	To     string `json:"to,omitempty"`
	Stream string `json:"stream,omitempty"`
	Sig    string `json:"sig"`
}

func (s *Signer) hello(role, relayName, fleet, to, stream string) hello {
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	h := hello{V: 1, Role: role, Relay: relayName, Fleet: fleet, Key: hex.EncodeToString(s.pub),
		TS: time.Now().UnixMilli(), Nonce: hex.EncodeToString(nonce[:]), To: to, Stream: stream}
	msg := fmt.Sprintf("covey-relay/1\n%s\n%s\n%s\n%d\n%s\n%s\n%s", h.Role, h.Relay, h.Fleet, h.TS, h.Nonce, h.To, h.Stream)
	h.Sig = hex.EncodeToString(ed25519.Sign(s.key, []byte(msg)))
	return h
}

type serverMsg struct {
	T      string          `json:"t"`
	Code   string          `json:"code,omitempty"`
	Stream string          `json:"stream,omitempty"`
	From   string          `json:"from,omitempty"`
	Via    string          `json:"via,omitempty"`
	Epoch  int64           `json:"epoch,omitempty"`
	Peers  json.RawMessage `json:"peers,omitempty"`
}

// ServerError is a relay refusal such as "unreachable" or "auth".
type ServerError struct{ Code, Relay string }

func (e *ServerError) Error() string { return "relay " + e.Relay + ": " + e.Code }

// Client opens relay connections for one device.
type Client struct {
	Signer *Signer
	Fleet  string
	Relays []Endpoint
	// HTTPClient is optional; tests use it to reach a local relay.
	HTTPClient *http.Client
	// Parked is the number of idle connections kept per relay when listening;
	// 0 means the default and a negative value disables parking.
	Parked int

	preferFallback sync.Map // relay name -> time.Time
}

func (c *Client) urls(ep Endpoint) []string {
	if ep.Fallback == "" {
		return []string{ep.URL}
	}
	if t, ok := c.preferFallback.Load(ep.Name); ok && time.Since(t.(time.Time)) < fallbackHold {
		return []string{ep.Fallback, ep.URL}
	}
	return []string{ep.URL, ep.Fallback}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   false, // WebSocket upgrade needs HTTP/1.1
	}}
}

// open dials one relay, sends a signed hello and returns the socket and first reply.
func (c *Client) open(ctx context.Context, ep Endpoint, role, to, stream string) (*websocket.Conn, serverMsg, error) {
	if c.Signer == nil || c.Fleet == "" {
		return nil, serverMsg{}, ErrNotEnabled
	}
	var errs []error
	for _, u := range c.urls(ep) {
		ws, m, err := c.openURL(ctx, ep, u, role, to, stream)
		var se *ServerError
		if err == nil || errors.As(err, &se) || ctx.Err() != nil {
			return ws, m, err // the relay answered; the other URL would get the same answer
		}
		errs = append(errs, err)
		if u == ep.URL && ep.Fallback != "" {
			c.preferFallback.Store(ep.Name, time.Now())
		} else if u == ep.Fallback {
			c.preferFallback.Delete(ep.Name)
		}
	}
	return nil, serverMsg{}, errors.Join(errs...)
}

func (c *Client) openURL(ctx context.Context, ep Endpoint, u, role, to, stream string) (*websocket.Conn, serverMsg, error) {
	ws, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: c.httpClient()})
	if err != nil {
		return nil, serverMsg{}, fmt.Errorf("relay %s: %w", ep.Name, err)
	}
	ws.SetReadLimit(maxMessage)
	b, _ := json.Marshal(c.Signer.hello(role, ep.Name, c.Fleet, to, stream))
	if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
		ws.CloseNow()
		return nil, serverMsg{}, err
	}
	m, err := readMsg(ctx, ws)
	if err != nil {
		ws.CloseNow()
		return nil, serverMsg{}, fmt.Errorf("relay %s: %w", ep.Name, err)
	}
	if m.T == "error" {
		ws.CloseNow()
		return nil, m, &ServerError{Code: m.Code, Relay: ep.Name}
	}
	return ws, m, nil
}

func readMsg(ctx context.Context, ws *websocket.Conn) (serverMsg, error) {
	typ, b, err := ws.Read(ctx)
	if err != nil {
		return serverMsg{}, err
	}
	if typ != websocket.MessageText {
		return serverMsg{}, errors.New("unexpected binary message")
	}
	var m serverMsg
	return m, json.Unmarshal(b, &m)
}

func wrap(ws *websocket.Conn, relayName string) net.Conn { return newWSConn(ws, relayName) }

// keepalive pings so carrier NAT mappings stay open and a dead path closes in seconds.
func keepalive(ctx context.Context, ws *websocket.Conn, c net.Conn) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := ws.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				_ = c.Close()
				return
			}
		}
	}
}

// Dial races every relay and keeps the first joined stream to the target device.
func (c *Client) Dial(ctx context.Context, target string) (net.Conn, error) {
	if len(c.Relays) == 0 {
		return nil, ErrNotEnabled
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, len(c.Relays))
	for _, ep := range c.Relays {
		go func(ep Endpoint) {
			ws, _, err := c.open(ctx, ep, "dial", target, "")
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{conn: wrap(ws, ep.Name)}
		}(ep)
	}
	var errs []error
	var winner net.Conn
	for range c.Relays {
		r := <-results
		if r.err != nil {
			errs = append(errs, r.err)
			continue
		}
		if winner == nil {
			winner = r.conn
			cancel() // stop slower relays; their late streams are closed below
			continue
		}
		_ = r.conn.Close()
	}
	if winner != nil {
		return winner, nil
	}
	for _, e := range errs {
		var se *ServerError
		if errors.As(e, &se) && se.Code == "unreachable" {
			return nil, ErrUnreachable
		}
	}
	return nil, errors.Join(errs...)
}

// Peer is a device the relay lets this device see.
type Peer struct {
	ID    string   `json:"id"`
	Relay []string `json:"relays"`
}

// List returns visible online devices across relays.
func (c *Client) List(ctx context.Context) ([]Peer, map[string]error) {
	seen := map[string]*Peer{}
	failures := map[string]error{}
	var order []string
	for _, ep := range c.Relays {
		peers, err := c.list(ctx, ep)
		if err != nil {
			failures[ep.Name] = err
			continue
		}
		for _, id := range peers {
			if seen[id] == nil {
				seen[id] = &Peer{ID: id}
				order = append(order, id)
			}
			seen[id].Relay = append(seen[id].Relay, ep.Name)
		}
	}
	out := make([]Peer, 0, len(order))
	for _, id := range order {
		out = append(out, *seen[id])
	}
	return out, failures
}

func (c *Client) list(ctx context.Context, ep Endpoint) ([]string, error) {
	ws, _, err := c.open(ctx, ep, "query", "", "")
	if err != nil {
		return nil, err
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"t":"list"}`)); err != nil {
		return nil, err
	}
	m, err := readMsg(ctx, ws)
	if err != nil {
		return nil, err
	}
	if m.T != "peers" {
		return nil, &ServerError{Code: m.Code, Relay: ep.Name}
	}
	var peers []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(m.Peers, &peers); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(peers))
	for _, p := range peers {
		ids = append(ids, p.ID)
	}
	return ids, nil
}

// PushPolicy sends an owner-signed policy to every relay. Only the fleet owner may push.
func (c *Client) PushPolicy(ctx context.Context, doc []byte) map[string]error {
	sig := c.Signer.Sign(doc)
	msg, _ := json.Marshal(map[string]string{"t": "policy", "doc": base64.StdEncoding.EncodeToString(doc), "sig": sig})
	out := map[string]error{}
	for _, ep := range c.Relays {
		out[ep.Name] = func() error {
			ws, _, err := c.open(ctx, ep, "query", "", "")
			if err != nil {
				return err
			}
			defer ws.CloseNow()
			if err := ws.Write(ctx, websocket.MessageText, msg); err != nil {
				return err
			}
			m, err := readMsg(ctx, ws)
			if err != nil {
				return err
			}
			if m.T != "policy_ok" {
				return &ServerError{Code: m.Code, Relay: ep.Name}
			}
			return nil
		}()
	}
	return out
}

// DevicePolicy and Policy mirror the relay's signed policy document.
type DevicePolicy struct {
	Listen bool     `json:"listen"`
	See    []string `json:"see"`
	Dial   []string `json:"dial"`
}

type Policy struct {
	V       int                     `json:"v"`
	Fleet   string                  `json:"fleet"`
	Epoch   int64                   `json:"epoch"`
	Devices map[string]DevicePolicy `json:"devices"`
}

const (
	ClassTrusted = "trusted"
	ClassLimited = "limited"
)

// BuildPolicy turns owner-approved peers into a relay policy. Trusted devices see and dial
// every approved device; limited devices see and dial only the owner.
func BuildPolicy(owner string, peers map[string]string, epoch int64) ([]byte, error) {
	p := Policy{V: 1, Fleet: owner, Epoch: epoch, Devices: map[string]DevicePolicy{
		owner: {Listen: true, See: []string{"*"}, Dial: []string{"*"}},
	}}
	for id, class := range peers {
		if id == owner {
			continue
		}
		switch class {
		case ClassTrusted:
			p.Devices[id] = DevicePolicy{Listen: true, See: []string{"*"}, Dial: []string{"*"}}
		case ClassLimited:
			p.Devices[id] = DevicePolicy{Listen: true, See: []string{owner}, Dial: []string{owner}}
		default:
			return nil, fmt.Errorf("unknown relay class %q", class)
		}
	}
	return json.Marshal(p)
}

// Listener accepts relayed streams from every relay, keeping a control connection and
// parked connections on each so dials connect without extra round trips.
type Listener struct {
	client  *Client
	ctx     context.Context
	cancel  context.CancelFunc
	conns   chan net.Conn
	mu      sync.Mutex
	status  map[string]string
	closeMu sync.Once
}

func (c *Client) Listen(ctx context.Context) *Listener {
	ctx, cancel := context.WithCancel(ctx)
	l := &Listener{client: c, ctx: ctx, cancel: cancel, conns: make(chan net.Conn), status: map[string]string{}}
	for _, ep := range c.Relays {
		go l.control(ep)
		parked := c.Parked
		if parked == 0 {
			parked = parkedPerRelay
		}
		for range max(parked, 0) {
			go l.park(ep)
		}
	}
	return l
}

func (l *Listener) setStatus(name, s string) {
	l.mu.Lock()
	l.status[name] = s
	l.mu.Unlock()
}

// Status reports "connected" or the last error per relay.
func (l *Listener) Status() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]string, len(l.status))
	for k, v := range l.status {
		out[k] = v
	}
	return out
}

func backoff(ctx context.Context, attempt int) bool {
	d := time.Second << min(attempt, 5) // 1 s … 32 s
	jitter, _ := rand.Int(rand.Reader, big.NewInt(int64(d/2)+1))
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d/2 + time.Duration(jitter.Int64())):
		return true
	}
}

func (l *Listener) deliver(conn net.Conn) {
	select {
	case l.conns <- conn:
	case <-l.ctx.Done():
		_ = conn.Close()
	}
}

func (l *Listener) control(ep Endpoint) {
	for attempt := 0; l.ctx.Err() == nil; attempt++ {
		ws, _, err := l.client.open(l.ctx, ep, "control", "", "")
		if err != nil {
			l.setStatus(ep.Name, err.Error())
			if !backoff(l.ctx, attempt) {
				return
			}
			continue
		}
		attempt = 0
		l.setStatus(ep.Name, "connected")
		ctx, cancel := context.WithCancel(l.ctx)
		go func() {
			t := time.NewTicker(pingEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					pctx, pc := context.WithTimeout(ctx, pingTimeout)
					if ws.Ping(pctx) != nil {
						ws.CloseNow()
					}
					pc()
				}
			}
		}()
		for {
			m, err := readMsg(ctx, ws)
			if err != nil {
				l.setStatus(ep.Name, "reconnecting: "+err.Error())
				break
			}
			if m.T == "incoming" && m.Stream != "" {
				go l.accept(ep, m.Stream)
			}
		}
		cancel()
		ws.CloseNow()
		if !backoff(l.ctx, 0) {
			return
		}
	}
}

func (l *Listener) accept(ep Endpoint, stream string) {
	ctx, cancel := context.WithTimeout(l.ctx, 8*time.Second)
	defer cancel()
	ws, m, err := l.client.open(ctx, ep, "accept", "", stream)
	if err != nil || m.T != "incoming" {
		if ws != nil {
			ws.CloseNow()
		}
		return
	}
	l.deliver(wrap(ws, ep.Name))
}

// park keeps one idle authenticated connection; when a dial claims it, it becomes a stream
// and a replacement is opened at once.
func (l *Listener) park(ep Endpoint) {
	for attempt := 0; l.ctx.Err() == nil; attempt++ {
		ws, m, err := l.client.open(l.ctx, ep, "park", "", "")
		if err != nil || m.T != "parked" {
			if ws != nil {
				ws.CloseNow()
			}
			if !backoff(l.ctx, attempt) {
				return
			}
			continue
		}
		attempt = 0
		ctx, cancel := context.WithCancel(l.ctx)
		go func() {
			t := time.NewTicker(pingEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					pctx, pc := context.WithTimeout(ctx, pingTimeout)
					if ws.Ping(pctx) != nil {
						ws.CloseNow()
					}
					pc()
				}
			}
		}()
		m, err = readMsg(ctx, ws)
		cancel()
		if err == nil && m.T == "incoming" {
			go l.deliver(wrap(ws, ep.Name))
			continue
		}
		ws.CloseNow()
		if !backoff(l.ctx, 0) {
			return
		}
	}
}

func (l *Listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (l *Listener) Close() error {
	l.closeMu.Do(l.cancel)
	return nil
}

func (l *Listener) Addr() net.Addr { return relayAddr("covey-relay") }

type relayAddr string

func (relayAddr) Network() string  { return ID }
func (a relayAddr) String() string { return string(a) }

// Provider adapts the client to the transport registry. Candidate.DeviceID is the target.
type Provider struct{ Client *Client }

func (*Provider) ID() string { return ID }
func (*Provider) Capabilities() transport.Capabilities {
	return transport.Capabilities{Version: transport.ContractVersion, Streams: true}
}
func (*Provider) DiscoverCandidates(context.Context) ([]transport.Candidate, error) { return nil, nil }
func (p *Provider) Probe(_ context.Context, c transport.Candidate) (transport.Candidate, error) {
	c.Transport, c.PathKind, c.Direct = ID, "relay", false
	if c.Endpoint == "" {
		c.Endpoint = EndpointHost
	}
	c.Cost = p.NetworkCost(c)
	return c, nil
}
func (p *Provider) Dial(ctx context.Context, c transport.Candidate) (net.Conn, error) {
	if p.Client == nil {
		return nil, ErrNotEnabled
	}
	return p.Client.Dial(ctx, strings.ToLower(c.DeviceID))
}
func (p *Provider) Listen(ctx context.Context, _ string) (net.Listener, error) {
	if p.Client == nil {
		return nil, ErrNotEnabled
	}
	return p.Client.Listen(ctx), nil
}
func (*Provider) NetworkCost(transport.Candidate) transport.NetworkCost {
	return transport.NetworkCost{Internet: true, Relayed: true}
}
func (*Provider) Close() error { return nil }
