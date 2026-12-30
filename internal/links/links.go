// Package links is the public contract between Covey and a link plugin, which carries connections between devices (docs/PLUGINS.md): one JSON line each way on a private socket, then the raw stream.
package links

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"covey/internal/netgw/socket"
)

// Version of the contract. A plugin answers requests of a version it does not know with an error.
const Version = 1

// States a link reports.
const (
	Running  = "running"
	Starting = "starting"
	Login    = "login" // the owner must sign in, see Reply.LoginURL
	Off      = "off"   // installed but not set up
)

// Operations.
const (
	OpStatus = "status"
	OpProbe  = "probe"
	OpOnline = "online"
	OpDial   = "dial"
)

const (
	maxLine      = 64 << 10
	replyTimeout = 25 * time.Second
)

// Request is one line from Covey to the link.
type Request struct {
	Version int    `json:"covey_link"`
	Op      string `json:"op"`
	// Peer is the paired device's ID. Covey checks its identity itself once the stream is open.
	Peer string `json:"peer,omitempty"`
	// Endpoint is an address of that device in the link's own form, as its link reported it.
	Endpoint string `json:"endpoint,omitempty"`
	// Network, when set, is the only network (Android handle) the stream may use.
	Network string `json:"network,omitempty"`
	// Options are the owner's choices for this link, by its own names.
	Options map[string]string `json:"options,omitempty"`
}

// Reply is the link's answer line. After an accepted dial the connection carries the raw stream.
type Reply struct {
	Version int    `json:"covey_link"`
	Error   string `json:"error,omitempty"`
	// NetworkChanged: a dial failed because Request.Network is not the link's network.
	NetworkChanged bool `json:"network_changed,omitempty"`

	// status
	State    string `json:"state,omitempty"`
	Detail   string `json:"detail,omitempty"`
	LoginURL string `json:"login_url,omitempty"`
	// Endpoints are the addresses other devices reach this one at.
	Endpoints []string `json:"endpoints,omitempty"`

	// online: the peer can be reached without waking it up.
	Online bool `json:"online,omitempty"`

	// probe and dial
	Endpoint  string  `json:"endpoint,omitempty"` // when another one than asked for is used
	Path      string  `json:"path,omitempty"`     // such as direct
	Relay     string  `json:"relay,omitempty"`
	Direct    bool    `json:"direct,omitempty"`
	RTTMillis float64 `json:"rtt_ms,omitempty"`
	// Counted: the link records the stream's network bytes itself.
	Counted bool `json:"counted,omitempty"`
}

// Incoming is the line a link sends before the raw stream when it hands Covey a connection from
// another device, on the socket named by COVEY_LINK_INCOMING.
type Incoming struct {
	Version int    `json:"covey_link"`
	Link    string `json:"link"`
	// From is the other end's address in the link, for display.
	From string `json:"from,omitempty"`
	// Tags are the ones Tailscale verified for the other end (Covey's own Tailscale link only).
	Tags    []string `json:"tags,omitempty"`
	Counted bool     `json:"counted,omitempty"`
}

// ErrNetworkChanged means the stream could not use the network it was limited to.
var ErrNetworkChanged = errors.New("the network for this connection changed")

// readLine reads one JSON line and returns what follows it as part of the connection.
func readLine(c net.Conn, v any) (net.Conn, error) {
	r := bufio.NewReaderSize(c, maxLine)
	line, err := r.ReadSlice('\n')
	if err != nil {
		return nil, fmt.Errorf("no valid answer from the link: %w", err)
	}
	if err = json.Unmarshal(line, v); err != nil {
		return nil, errors.New("no valid answer from the link")
	}
	return &Conn{Conn: c, r: r}, nil
}

// Conn is a stream whose first line was read.
type Conn struct {
	net.Conn
	r    *bufio.Reader
	from net.Addr
}

func (c *Conn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CloseWrite ends one direction, which terminals and downloads rely on.
func (c *Conn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}

// RemoteAddr is the other device's address in the link when the link named one.
func (c *Conn) RemoteAddr() net.Addr {
	if c.from != nil {
		return c.from
	}
	return c.Conn.RemoteAddr()
}

// Ask sends one request to the link listening on path. For an accepted dial it also returns the stream.
func Ask(ctx context.Context, path string, req Request) (Reply, net.Conn, error) {
	var out Reply
	d := socket.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return out, nil, err
	}
	keep := false
	defer func() {
		if !keep {
			c.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(replyTimeout))
	req.Version = Version
	if err = json.NewEncoder(c).Encode(req); err != nil {
		return out, nil, err
	}
	stream, err := readLine(c, &out)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out, nil, err
	}
	switch {
	case out.NetworkChanged:
		return out, nil, ErrNetworkChanged
	case out.Error != "":
		return out, nil, errors.New(out.Error)
	case out.Version != Version:
		return out, nil, errors.New("the link is for another version of Covey")
	}
	if req.Op != OpDial {
		return out, nil, nil
	}
	if !stop() {
		return out, nil, ctx.Err()
	}
	_ = c.SetDeadline(time.Time{})
	keep = true
	return out, stream, nil
}

// Handler is what a link does.
type Handler interface {
	Status(ctx context.Context) Reply
	Probe(ctx context.Context, req Request) Reply
	Online(ctx context.Context, req Request) Reply
	Dial(ctx context.Context, req Request) (net.Conn, Reply)
}

// Serve answers link requests on ln. Connections that start with anything but a JSON line go to
// the returned listener, for a program that also serves HTTP on its socket.
func Serve(ctx context.Context, ln net.Listener, h Handler) net.Listener {
	web := NewQueue(ln.Addr())
	go func() {
		defer web.Close()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				r := bufio.NewReaderSize(c, maxLine)
				first, err := r.Peek(1)
				if err != nil {
					c.Close()
					return
				}
				in := &Conn{Conn: c, r: r}
				if first[0] != '{' {
					web.Put(in)
					return
				}
				handle(ctx, in, h)
			}()
		}
	}()
	return web
}

func handle(ctx context.Context, c *Conn, h Handler) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	_ = c.SetDeadline(time.Now().Add(replyTimeout))
	line, err := c.r.ReadSlice('\n')
	var req Request
	if err != nil {
		return
	}
	var out Reply
	var peer net.Conn
	switch {
	case json.Unmarshal(line, &req) != nil || req.Version != Version:
		out.Error = "unsupported request"
	case req.Op == OpStatus:
		out = h.Status(ctx)
	case req.Op == OpProbe:
		out = h.Probe(ctx, req)
	case req.Op == OpOnline:
		out = h.Online(ctx, req)
	case req.Op == OpDial:
		peer, out = h.Dial(ctx, req)
	default:
		out.Error = "unsupported request"
	}
	out.Version = Version
	err = json.NewEncoder(c).Encode(out)
	if peer == nil {
		return
	}
	if err != nil {
		peer.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	cancel()
	Splice(c, peer)
}

// Splice copies both ways until both directions ended, then closes both ends.
func Splice(a, b net.Conn) {
	var wg sync.WaitGroup
	one := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if w, ok := dst.(interface{ CloseWrite() error }); err != nil || !ok || w.CloseWrite() != nil {
			// The end cannot be passed on by itself: the stream is over.
			a.Close()
			b.Close()
		}
	}
	wg.Go(func() { one(a, b) })
	wg.Go(func() { one(b, a) })
	wg.Wait()
	a.Close()
	b.Close()
}

// Deliver hands a connection from another device to Covey and carries it until it ends.
func Deliver(path string, in Incoming, c net.Conn) error {
	d := socket.Dialer{Timeout: 3 * time.Second}
	core, err := d.DialContext(context.Background(), "unix", path)
	if err != nil {
		c.Close()
		return err
	}
	in.Version = Version
	if err = json.NewEncoder(core).Encode(in); err != nil {
		core.Close()
		c.Close()
		return err
	}
	Splice(core, c)
	return nil
}

// AcceptIncoming reads the first line of a connection a link hands over.
func AcceptIncoming(c net.Conn) (net.Conn, Incoming, error) {
	var in Incoming
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	stream, err := readLine(c, &in)
	if err == nil && (in.Version != Version || in.Link == "") {
		err = errors.New("unsupported link")
	}
	if err != nil {
		c.Close()
		return nil, in, err
	}
	_ = c.SetReadDeadline(time.Time{})
	if from, err := netip.ParseAddrPort(in.From); err == nil {
		stream.(*Conn).from = net.TCPAddrFromAddrPort(from)
	}
	return stream, in, nil
}

// Queue is a listener whose connections are put in by hand.
type Queue struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func NewQueue(addr net.Addr) *Queue {
	return &Queue{addr: addr, ch: make(chan net.Conn), done: make(chan struct{})}
}

// Put hands c to Accept, or closes it when the listener is closed.
func (q *Queue) Put(c net.Conn) {
	select {
	case q.ch <- c:
	case <-q.done:
		c.Close()
	}
}

func (q *Queue) Accept() (net.Conn, error) {
	select {
	case c := <-q.ch:
		return c, nil
	case <-q.done:
		return nil, net.ErrClosed
	}
}

func (q *Queue) Close() error {
	q.once.Do(func() { close(q.done) })
	return nil
}

func (q *Queue) Addr() net.Addr { return q.addr }
