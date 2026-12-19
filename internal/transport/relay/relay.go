// Package relay is the covey-relay transport: authenticated byte streams joined by the
// owner's relays over WebSocket/HTTPS (docs/RELAY.md). Covey's own mTLS runs inside each
// stream, so the relay cannot read or alter feature traffic.
package relay

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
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
	"net/url"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"covey/internal/netstats"

	"covey/internal/transport"
)

const (
	ID         = "relay"
	Path       = "/.covey-relay/v1/ws"
	maxMessage = 1 << 20
	// parkedPerRelay idle authenticated connections let a dial start without a handshake.
	parkedPerRelay = 2
)

// EndpointHost is the synthetic HTTP host used for agent requests carried by a relay stream.
const EndpointHost = "relay.covey:443"

// Default keepalive timing. Active streams ping often so a dead mobile path is dropped
// within about 15 s; idle control and parked connections ping only as often as carrier
// NAT tables need, so a phone's radio is not kept awake.
const (
	defaultPingEvery     = 10 * time.Second
	defaultPingTimeout   = 5 * time.Second
	defaultIdlePingEvery = 25 * time.Second
)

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
	// Grant and GrantSig: an owner-signed join pass that lets an invited, not yet
	// approved device dial only the owner.
	Grant    string `json:"grant,omitempty"`
	GrantSig string `json:"grant_sig,omitempty"`
}

// SignGrant creates the owner's join pass for invited devices (valid until expires,
// at most 24 hours).
func SignGrant(owner *Signer, expires time.Time) (doc, sig string) {
	b, _ := json.Marshal(map[string]any{"v": 1, "kind": "join", "fleet": owner.ID, "expires": expires.UnixMilli()})
	return base64.StdEncoding.EncodeToString(b), owner.Sign(b)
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
	T           string          `json:"t"`
	Name        string          `json:"name,omitempty"`
	Fleets      []string        `json:"fleets,omitempty"`
	Ver         string          `json:"version,omitempty"`
	PolicyEpoch int64           `json:"policy_epoch,omitempty"`
	Code        string          `json:"code,omitempty"`
	Stream      string          `json:"stream,omitempty"`
	From        string          `json:"from,omitempty"`
	Via         string          `json:"via,omitempty"`
	Epoch       int64           `json:"epoch,omitempty"`
	Peers       json.RawMessage `json:"peers,omitempty"`
	Owners      []string        `json:"owners,omitempty"`
	Devices     json.RawMessage `json:"devices,omitempty"`
	// Push is the Firebase client options a relay with a push gateway announces in "ready".
	Push json.RawMessage `json:"push,omitempty"`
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

	// Grant and GrantSig are an invitation's join pass, used only when dialing the fleet owner.
	Grant, GrantSig string
	// Resolve overrides DNS resolution (tests); nil uses the system resolver.
	Resolve func(context.Context, string) ([]net.IPAddr, error)
	// Keepalive overrides (zero means the default), mainly for tests.
	PingEvery, PingTimeout, IdlePingEvery time.Duration
	// PushToken is this device's push (FCM) token. A listening device registers it with
	// every relay that can wake devices, or clears it there when empty.
	PushToken string
	// OnConnected, when set, is called each time a listener's control connection to a
	// relay is up (the Android app holds a wake lock from a push wake until then).
	OnConnected func(relay string)
	// DNSCache, when set, keeps each relay host's last resolved addresses across processes
	// (every `ssh NAME` starts a new one), so a network whose DNS fails still reaches a relay.
	DNSCache DNSCache

	preferFallback sync.Map // relay name -> time.Time
}

func pick(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

func (c *Client) pingEvery() time.Duration     { return pick(c.PingEvery, defaultPingEvery) }
func (c *Client) pingTimeout() time.Duration   { return pick(c.PingTimeout, defaultPingTimeout) }
func (c *Client) idlePingEvery() time.Duration { return pick(c.IdlePingEvery, defaultIdlePingEvery) }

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
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         c.dialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2:   false, // WebSocket upgrade needs HTTP/1.1
			// Every dial gets its own transport and an upgrade takes the connection over, so
			// a pooled connection is never reused: one kept after a refused upgrade stays
			// open for the life of the process.
			DisableKeepAlives: true,
		},
		CheckRedirect: noRedirect,
	}
}

// noRedirect refuses redirects: a relay never sends one, but a mobile carrier's filter
// answers plain-HTTP port 80 with a redirect to its block page (Jazz's
// filter.ncnd.jazz.com.pk). Following it dialled that host, saved its addresses as a relay
// host's, and left the connections open; refusing it fails the ws:// attempt at once so
// the wss:// fallback is tried.
func noRedirect(req *http.Request, _ []*http.Request) error {
	return fmt.Errorf("relay %s answered with a redirect (a network filter or captive portal?)", req.URL.Host)
}

// lastGoodIPs remembers each relay host's last resolved addresses (process-wide).
var lastGoodIPs sync.Map // host -> []net.IPAddr

// DNSCache stores relay host addresses between processes.
type DNSCache interface {
	Load(host string) []net.IPAddr
	Save(host string, ips []net.IPAddr)
}

// ErrNoInternet means no relay could even be looked up or reached: the network has no
// working internet (a phone hotspot without mobile data, a captive portal), so only direct
// routes can work.
var ErrNoInternet = errors.New("no internet on this network: the relays cannot be reached")

// offline reports whether err is a failure to find or reach a relay at all (DNS, no route,
// a connect timeout), as opposed to a relay that answered and refused.
func offline(err error) bool {
	var dnsErr *net.DNSError
	var opErr *net.OpError
	switch {
	case errors.As(err, &dnsErr):
		return true
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return true
	case errors.As(err, &opErr) && opErr.Op == "dial" && opErr.Timeout():
		return true
	}
	return false
}

// dialContext resolves the relay host itself so a DNS failure on a flaky mobile network
// falls back to the last addresses that worked. TLS and the Host header still use the name.
func (c *Client) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	// No TCP keepalive: WebSocket pings (10 s on streams, 25 s idle) already hold the NAT
	// mapping and catch a dead path, and extra probes only wake the radio more often.
	d := &gwsocket.Dialer{Timeout: 10 * time.Second, KeepAlive: -1}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) != nil {
		conn, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return netstats.Dialed(ctx, conn, ID), nil
	}
	resolve := c.Resolve
	if resolve == nil {
		resolve = gwsocket.LookupIPAddr
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	ips, lerr := resolve(lctx, host)
	cancel()
	if lerr == nil && len(ips) > 0 {
		lastGoodIPs.Store(host, ips)
		if c.DNSCache != nil {
			c.DNSCache.Save(host, ips)
		}
	} else if cached, ok := lastGoodIPs.Load(host); ok {
		ips = cached.([]net.IPAddr)
	} else if saved := c.savedIPs(host); len(saved) > 0 {
		ips = saved
	} else {
		if lerr == nil {
			lerr = errors.New("no addresses")
		}
		return nil, lerr
	}
	var errs []error
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return netstats.Dialed(ctx, conn, ID), nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

func (c *Client) savedIPs(host string) []net.IPAddr {
	if c.DNSCache == nil {
		return nil
	}
	return c.DNSCache.Load(host)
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
	h := c.Signer.hello(role, ep.Name, c.Fleet, to, stream)
	if role == "dial" && c.Grant != "" {
		h.Grant, h.GrantSig = c.Grant, c.GrantSig
	}
	b, _ := json.Marshal(h)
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

// wrap turns a stream socket into a connection; meter is its TCP connection's (from the
// slot the stream was opened with), so a server can count the stream's service.
func (c *Client) wrap(ws *websocket.Conn, relayName string, meter *netstats.Meter) net.Conn {
	w := newWSConn(ws, relayName, c.pingEvery(), c.pingTimeout())
	w.meter = meter
	return w
}

// keepalive pings so carrier NAT mappings stay open and a dead path closes in seconds.
func keepalive(ctx context.Context, ws *websocket.Conn, c *wsConn, every, wait time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, wait)
			err := ws.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				c.abort()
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
			slot := &netstats.Slot{}
			ws, _, err := c.open(netstats.WithSlot(ctx, slot), ep, "dial", target, "")
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{conn: c.wrap(ws, ep.Name, slot.Meter())}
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
	allOffline := len(errs) > 0
	for _, e := range errs {
		var se *ServerError
		if errors.As(e, &se) && se.Code == "unreachable" {
			return nil, ErrUnreachable
		}
		allOffline = allOffline && offline(e)
	}
	if allOffline && ctx.Err() == nil {
		why := "the relays do not answer"
		for _, e := range errs {
			var dnsErr *net.DNSError
			if errors.As(e, &dnsErr) {
				why = "relay names do not resolve"
			}
		}
		return nil, fmt.Errorf("%w (%s)", ErrNoInternet, why)
	}
	return nil, errors.Join(errs...)
}

// Info is a relay's public description.
type Info struct {
	Name    string   `json:"name"`
	Fleets  []string `json:"fleets"`
	Version string   `json:"version"`
}

// FetchInfo asks the relay at url for its name and owner fleets.
func FetchInfo(ctx context.Context, hc *http.Client, url string) (Info, error) {
	if hc == nil {
		hc = (&Client{}).httpClient()
	}
	ws, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: hc})
	if err != nil {
		return Info{}, err
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"t":"info"}`)); err != nil {
		return Info{}, err
	}
	m, err := readMsg(ctx, ws)
	if err != nil {
		return Info{}, err
	}
	if m.T != "info" || m.Name == "" {
		return Info{}, errors.New("not a covey-relay")
	}
	return Info{Name: m.Name, Fleets: m.Fleets, Version: m.Ver}, nil
}

// ResolveHost turns what a user types (a host name, an IP, host:port or a ws/wss URL) into
// an Endpoint, learning the relay's name from the relay. A bare host gets a plain ws://
// primary on port 80 and a wss:// fallback on 443; an explicit port gets only ws://.
func ResolveHost(ctx context.Context, hc *http.Client, input string) (Endpoint, Info, error) {
	input = strings.TrimSpace(input)
	var primary, fallback string
	switch {
	case strings.HasPrefix(input, "ws://"), strings.HasPrefix(input, "wss://"):
		u, err := url.Parse(input)
		if err != nil || u.Host == "" {
			return Endpoint{}, Info{}, errors.New("invalid relay URL")
		}
		if u.Path == "" || u.Path == "/" {
			u.Path = Path
		}
		primary = u.String()
		if u.Scheme == "ws" && u.Port() == "" {
			u.Scheme = "wss"
			fallback = u.String()
		}
	default:
		host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(input, "http://"), "https://"), "/")
		if host == "" || strings.ContainsAny(host, "/?#@ ") {
			return Endpoint{}, Info{}, errors.New("enter a relay host name, IP address or ws:// URL")
		}
		h, port, err := net.SplitHostPort(host)
		if err != nil {
			h, port = strings.Trim(host, "[]"), ""
		}
		if net.ParseIP(h) == nil && !validHostname(h) {
			return Endpoint{}, Info{}, errors.New("invalid relay host")
		}
		if port != "" {
			primary = "ws://" + net.JoinHostPort(h, port) + Path
		} else {
			hostPart := h
			if ip := net.ParseIP(h); ip != nil && ip.To4() == nil {
				hostPart = "[" + h + "]"
			}
			primary, fallback = "ws://"+hostPart+Path, "wss://"+hostPart+Path
		}
	}
	var errs []error
	for _, u := range []string{primary, fallback} {
		if u == "" {
			continue
		}
		info, err := FetchInfo(ctx, hc, u)
		if err == nil {
			return Endpoint{Name: info.Name, URL: primary, Fallback: fallback}, info, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", u, err))
	}
	return Endpoint{}, Info{}, errors.Join(errs...)
}

func validHostname(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				return false
			}
		}
	}
	return true
}

// Prober holds an authenticated idle connection to one relay for measuring round trips.
type Prober struct{ ws *websocket.Conn }

// Probe opens a query connection to one relay.
func (c *Client) Probe(ctx context.Context, ep Endpoint) (*Prober, error) {
	ws, _, err := c.open(ctx, ep, "query", "", "")
	if err != nil {
		return nil, err
	}
	ws.CloseRead(context.Background()) // processes pongs
	return &Prober{ws: ws}, nil
}

// RTT measures one WebSocket ping round trip to the relay.
func (p *Prober) RTT(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	err := p.ws.Ping(ctx)
	return time.Since(start), err
}

func (p *Prober) Close() { p.ws.CloseNow() }

// NewEphemeralSigner creates a throwaway identity (benchmarks and tests).
func NewEphemeralSigner() (*Signer, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	spki := append([]byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}, pub...)
	sum := sha256.Sum256(spki)
	return &Signer{key: key, pub: pub, ID: hex.EncodeToString(sum[:])}, nil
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
	V     int    `json:"v"`
	Fleet string `json:"fleet"`
	Epoch int64  `json:"epoch"`
	// Owners may sign the next policy and see and dial everything. Older policies have
	// none, which means only the fleet's first owner.
	Owners  []string                `json:"owners,omitempty"`
	Devices map[string]DevicePolicy `json:"devices"`
}

// PolicyState is the policy a relay holds, as an owner reads it before changing it.
type PolicyState struct {
	Epoch   int64
	Owners  []string
	Devices map[string]DevicePolicy
}

// Classes reads each non-owner device's class back from its rights.
func (p PolicyState) Classes() map[string]string {
	out := map[string]string{}
	for id, d := range p.Devices {
		if slices.Contains(p.Owners, id) {
			continue
		}
		if slices.Contains(d.See, "*") {
			out[id] = ClassTrusted
		} else {
			out[id] = ClassLimited
		}
	}
	return out
}

// PolicyState reads the policy from every relay that answers and returns the newest.
// Only owners may ask; an older relay without this message answers with an error.
func (c *Client) PolicyState(ctx context.Context) (PolicyState, map[string]error) {
	var best PolicyState
	found := false
	errs := map[string]error{}
	for _, ep := range c.Relays {
		st, err := c.policyState(ctx, ep)
		if err != nil {
			errs[ep.Name] = err
			continue
		}
		if !found || st.Epoch > best.Epoch {
			best, found = st, true
		}
	}
	if !found {
		return PolicyState{}, errs
	}
	return best, errs
}

func (c *Client) policyState(ctx context.Context, ep Endpoint) (PolicyState, error) {
	ws, _, err := c.open(ctx, ep, "query", "", "")
	if err != nil {
		return PolicyState{}, err
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"t":"policy_get"}`)); err != nil {
		return PolicyState{}, err
	}
	m, err := readMsg(ctx, ws)
	if err != nil {
		return PolicyState{}, err
	}
	if m.T != "policy_state" {
		return PolicyState{}, &ServerError{Code: m.Code, Relay: ep.Name}
	}
	st := PolicyState{Epoch: m.Epoch, Owners: m.Owners, Devices: map[string]DevicePolicy{}}
	if len(m.Devices) > 0 {
		if err := json.Unmarshal(m.Devices, &st.Devices); err != nil {
			return PolicyState{}, err
		}
	}
	return st, nil
}

const (
	ClassTrusted = "trusted"
	ClassLimited = "limited"
)

// BuildPolicy is BuildPolicyFor with the fleet's first owner as the only owner.
func BuildPolicy(owner string, peers map[string]string, epoch int64) ([]byte, error) {
	return BuildPolicyFor(owner, []string{owner}, peers, epoch)
}

// BuildPolicyFor turns approved peers into a relay policy for a fleet. Owners see and
// dial everything. Trusted devices see and dial every approved device; limited devices
// see and dial only the owners.
func BuildPolicyFor(fleet string, owners []string, peers map[string]string, epoch int64) ([]byte, error) {
	owners = slices.Compact(slices.Sorted(slices.Values(owners)))
	if len(owners) == 0 {
		owners = []string{fleet}
	}
	p := Policy{V: 1, Fleet: fleet, Epoch: epoch, Owners: owners, Devices: map[string]DevicePolicy{}}
	for id, class := range peers {
		if slices.Contains(owners, id) {
			continue
		}
		switch class {
		case ClassTrusted:
			p.Devices[id] = DevicePolicy{Listen: true, See: []string{"*"}, Dial: []string{"*"}}
		case ClassLimited:
			p.Devices[id] = DevicePolicy{Listen: true, See: slices.Clone(owners), Dial: slices.Clone(owners)}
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
	epochs  map[string]int64
	owners  []string
	push    json.RawMessage
	closeMu sync.Once
}

// PushConfig returns the Firebase client options a relay announced, or nil when none of
// the connected relays can wake devices.
func (l *Listener) PushConfig() json.RawMessage {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.push)
}

// StatusNotApproved is reported while the owner has not approved this device on a relay.
const StatusNotApproved = "waiting for owner approval"

func (l *Listener) connected(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status[name] == "connected"
}

// MarkPolicy records that every relay now holds at least epoch (after a successful push).
func (l *Listener) MarkPolicy(epoch int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range l.epochs {
		l.epochs[k] = max(v, epoch)
	}
}

// Owners are the owner devices the relays last announced.
func (l *Listener) Owners() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.owners)
}

// PolicyEpochs reports the policy epoch each connected relay announced.
func (l *Listener) PolicyEpochs() map[string]int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]int64, len(l.epochs))
	for k, v := range l.epochs {
		out[k] = v
	}
	return out
}

func (c *Client) Listen(ctx context.Context) *Listener {
	ctx, cancel := context.WithCancel(ctx)
	l := &Listener{client: c, ctx: ctx, cancel: cancel, conns: make(chan net.Conn), status: map[string]string{}, epochs: map[string]int64{}}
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

// backoff waits d/2..d with d = 1 s << attempt, capped at 8 s: a device that lost its network
// is back within a few seconds of it returning (an unapproved device uses attempt 4: 8–16 s).
func backoff(ctx context.Context, attempt int) bool {
	d := time.Second << min(attempt, 4)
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
		ws, ready, err := l.client.open(l.ctx, ep, "control", "", "")
		if err != nil {
			var se *ServerError
			if errors.As(err, &se) && se.Code == "not_approved" {
				// Retrying faster cannot help until the owner approves this device.
				l.setStatus(ep.Name, StatusNotApproved)
				attempt = 4
			} else {
				l.setStatus(ep.Name, err.Error())
				attempt = min(attempt, 3)
			}
			if !backoff(l.ctx, attempt) {
				return
			}
			continue
		}
		attempt = 0
		l.mu.Lock()
		l.status[ep.Name] = "connected"
		l.epochs[ep.Name] = ready.PolicyEpoch
		l.owners = ready.Owners
		if len(ready.Push) > 0 {
			l.push = slices.Clone(ready.Push)
		}
		l.mu.Unlock()
		if l.client.OnConnected != nil {
			l.client.OnConnected(ep.Name)
		}
		if len(ready.Push) > 0 {
			// Only relays that can wake devices understand push_register.
			msg, _ := json.Marshal(map[string]string{"t": "push_register", "token": l.client.PushToken})
			wctx, wc := context.WithTimeout(l.ctx, 10*time.Second)
			_ = ws.Write(wctx, websocket.MessageText, msg)
			wc()
		}
		ctx, cancel := context.WithCancel(l.ctx)
		go func() {
			t := time.NewTicker(l.client.idlePingEvery())
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					pctx, pc := context.WithTimeout(ctx, l.client.pingTimeout())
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
	slot := &netstats.Slot{}
	ws, m, err := l.client.open(netstats.WithSlot(ctx, slot), ep, "accept", "", stream)
	if err != nil || m.T != "incoming" {
		if ws != nil {
			ws.CloseNow()
		}
		return
	}
	l.deliver(l.client.wrap(ws, ep.Name, slot.Meter()))
}

// park keeps one idle authenticated connection; when a dial claims it, it becomes a stream
// and a replacement is opened at once.
func (l *Listener) park(ep Endpoint) {
	for attempt := 0; l.ctx.Err() == nil; attempt++ {
		// Park only once the control connection is accepted, so an unapproved or
		// unreachable relay is not hit by every parked slot as well.
		if !l.connected(ep.Name) {
			select {
			case <-l.ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			attempt = -1
			continue
		}
		slot := &netstats.Slot{}
		ws, m, err := l.client.open(netstats.WithSlot(l.ctx, slot), ep, "park", "", "")
		if err != nil || m.T != "parked" {
			if ws != nil {
				ws.CloseNow()
			}
			if !backoff(l.ctx, min(attempt, 3)) {
				return
			}
			continue
		}
		attempt = 0
		ctx, cancel := context.WithCancel(l.ctx)
		go func() {
			t := time.NewTicker(l.client.idlePingEvery())
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					pctx, pc := context.WithTimeout(ctx, l.client.pingTimeout())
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
			go l.deliver(l.client.wrap(ws, ep.Name, slot.Meter()))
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
