// Package netstats counts Covey's own network bytes by service, transport and link (never the whole device's), and keeps per-process totals in the state folder so the app can show them.
package netstats

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
	"sync/atomic"
)

// Services. A metered connection starts as Covey (control: pairing, status, discovery,
// relay keepalives, alerts) and the server switches it per request.
const (
	ServiceCovey    = "covey"
	ServiceSSH      = "ssh"
	ServiceFiles    = "files"
	ServiceDesktop  = "desktop"
	ServiceTerminal = "terminal" // programs in Covey's terminal (Android: the app UID minus Covey's own bytes)
	ServiceTsnet    = "tsnet"    // the app's own Tailscale node: tunnel traffic not attributed to a service above
)

// Transports.
const (
	TransportLAN       = "lan"
	TransportRelay     = "relay"
	TransportTailnet   = "tailnet"
	TransportWireGuard = "wireguard"
)

// Key says what a byte was for, how it travelled and on which network link.
//
// Inner bytes travel inside a tunnel whose own (wire) bytes are counted separately, such as
// connections that reach the agent through the app's Tailscale node. Sums over the wire must
// skip them; service views use them.
type Key struct {
	Service   string `json:"service"`
	Transport string `json:"transport"`
	Link      string `json:"link"`
	Inner     bool   `json:"inner,omitempty"`
	Peer      string `json:"peer,omitempty"`
	Feature   string `json:"feature,omitempty"`
}

type counter struct{ rx, tx atomic.Int64 }

var (
	mu       sync.RWMutex
	counters = map[Key]*counter{}
	dirty    atomic.Bool
)

func get(k Key) *counter {
	mu.RLock()
	c := counters[k]
	mu.RUnlock()
	if c != nil {
		return c
	}
	mu.Lock()
	defer mu.Unlock()
	if c = counters[k]; c == nil {
		c = &counter{}
		counters[k] = c
	}
	return c
}

// Add counts bytes received and sent under k.
func Add(k Key, rx, tx int64) {
	if rx == 0 && tx == 0 {
		return
	}
	c := get(k)
	c.rx.Add(rx)
	c.tx.Add(tx)
	dirty.Store(true)
}

// Record is one key's totals.
type Record struct {
	Key
	Rx int64 `json:"rx"`
	Tx int64 `json:"tx"`
}

// Records returns this process's counters.
func Records() []Record {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Record, 0, len(counters))
	for k, c := range counters {
		if rx, tx := c.rx.Load(), c.tx.Load(); rx != 0 || tx != 0 {
			out = append(out, Record{Key: k, Rx: rx, Tx: tx})
		}
	}
	return out
}

// defaultService is what new meters in this process count as until a request says otherwise:
// `covey pull` counts as files, `agent-ssh-proxy` as SSH.
var defaultService atomic.Value

// SetDefaultService sets the service new meters in this process start with.
func SetDefaultService(s string) { defaultService.Store(s) }

func processService() string {
	if s, _ := defaultService.Load().(string); s != "" {
		return s
	}
	return ServiceCovey
}

// Meter counts one connection; its service can change while it is open.
type Meter struct{ e atomic.Pointer[meterEntry] }

type meterEntry struct {
	key Key
	c   *counter
}

// NewMeter starts a meter for transport and link; an empty service means this process's default.
func NewMeter(k Key) *Meter {
	if k.Service == "" {
		k.Service = processService()
	}
	m := &Meter{}
	m.e.Store(&meterEntry{key: k, c: get(k)})
	return m
}

// SetService switches what the connection's next bytes count as.
func (m *Meter) SetService(s string) {
	m.changeKey(func(k *Key) { k.Service = s })
}

// SetPeerFeature attributes this connection's subsequent bytes without double-counting them.
func (m *Meter) SetPeerFeature(peer, feature string) {
	m.changeKey(func(k *Key) { k.Peer, k.Feature = peer, feature })
}

func (m *Meter) changeKey(change func(*Key)) {
	if m == nil {
		return
	}
	for {
		entry := m.e.Load()
		k := entry.key
		change(&k)
		if k == entry.key || m.e.CompareAndSwap(entry, &meterEntry{key: k, c: get(k)}) {
			return
		}
	}
}

// Service is what the connection counts as now.
func (m *Meter) Service() string {
	if m == nil {
		return ""
	}
	return m.e.Load().key.Service
}

// Inner reports whether the bytes are also counted by the tunnel around the connection.
func (m *Meter) Inner() bool { return m != nil && m.e.Load().key.Inner }

// Transport is the link transport recorded on this meter (lan, relay, tailnet, wireguard).
func (m *Meter) Transport() string {
	if m == nil {
		return ""
	}
	return m.e.Load().key.Transport
}

// Add counts bytes on this connection.
func (m *Meter) Add(rx, tx int64) {
	if m == nil || (rx == 0 && tx == 0) {
		return
	}
	e := m.e.Load()
	e.c.rx.Add(rx)
	e.c.tx.Add(tx)
	dirty.Store(true)
}

// Conn counts a connection's bytes on its meter.
type Conn struct {
	net.Conn
	m *Meter
}

func (c *Conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.m.Add(int64(n), 0)
	return n, err
}

func (c *Conn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.m.Add(0, int64(n))
	return n, err
}

// CloseWrite half-closes when the wrapped connection can (TCP, relay streams).
func (c *Conn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

// Meter returns the connection's meter.
func (c *Conn) Meter() *Meter { return c.m }

// Unwrap returns the connection without the meter.
func (c *Conn) Unwrap() net.Conn { return c.Conn }

// Wrap meters conn. Transport "" is worked out from the local interface (tailscale*,
// wg*, else LAN); link "" is the interface that carries the local address. Loopback
// connections are not network traffic and are returned unmetered.
func Wrap(conn net.Conn, k Key) net.Conn {
	if conn == nil {
		return nil
	}
	if k.Link == "" {
		k.Link = LinkOf(conn.LocalAddr())
	}
	if k.Link == LinkLoopback {
		return conn
	}
	if k.Transport == "" {
		k.Transport = transportOfLink(k.Link)
	}
	return &Conn{Conn: conn, m: NewMeter(k)}
}

// MeterOf finds the meter under conn (through TLS and wrappers that expose one).
func MeterOf(conn net.Conn) *Meter {
	for i := 0; conn != nil && i < 8; i++ {
		if m, ok := conn.(interface{ Meter() *Meter }); ok {
			if mm := m.Meter(); mm != nil {
				return mm
			}
		}
		switch c := conn.(type) {
		case *tls.Conn:
			conn = c.NetConn()
		case interface{ Unwrap() net.Conn }:
			conn = c.Unwrap()
		default:
			return nil
		}
	}
	return nil
}

// Unwrap removes the meter from conn, if it has one.
func Unwrap(conn net.Conn) net.Conn {
	if c, ok := conn.(*Conn); ok {
		return c.Conn
	}
	return conn
}

// Listener meters every accepted connection with k (see Wrap for empty fields).
type Listener struct {
	net.Listener
	Key Key
}

// Listen meters ln's connections as transport ("" = from the interface).
func Listen(ln net.Listener, transport string) net.Listener {
	return &Listener{Listener: ln, Key: Key{Transport: transport}}
}

func (l *Listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return Wrap(c, l.Key), nil
}

// ServiceForPath is the service an mTLS request path belongs to.
func ServiceForPath(path string) string {
	switch {
	case path == "/v1/ssh":
		return ServiceSSH
	case path == "/v1/desktop":
		return ServiceDesktop
	case hasPrefix(path, "/v1/files/"), hasPrefix(path, "/v1/share/file"), hasPrefix(path, "/v1/share/folder"),
		hasPrefix(path, "/v1/termux-files/"), hasPrefix(path, "/v1/sync/"),
		hasPrefix(path, "/v1/update/package"), path == "/v1/speedtest":
		return ServiceFiles
	}
	return ServiceCovey
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

// Slot carries the meter of a connection dialled deep inside a library (such as the TCP
// connection under a WebSocket) back to the code that asked for it.
type Slot struct{ m atomic.Pointer[Meter] }

type slotKey struct{}

// WithSlot returns ctx carrying s.
func WithSlot(ctx context.Context, s *Slot) context.Context {
	return context.WithValue(ctx, slotKey{}, s)
}

// Meter is the meter of the connection dialled with the slot's context, or nil.
func (s *Slot) Meter() *Meter {
	if s == nil {
		return nil
	}
	return s.m.Load()
}

// Dialed meters a connection a dialer just opened for transport, and fills the slot in ctx.
func Dialed(ctx context.Context, conn net.Conn, transport string) net.Conn {
	w := Wrap(conn, Key{Transport: transport})
	if c, ok := w.(*Conn); ok {
		if s, _ := ctx.Value(slotKey{}).(*Slot); s != nil {
			s.m.Store(c.m)
		}
	}
	return w
}
