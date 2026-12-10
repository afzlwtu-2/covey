package relay

import (
	"context"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"

	"covey/internal/netstats"
)

// wsConn is a net.Conn over binary WebSocket messages with ordinary deadline semantics:
// an expired read deadline interrupts Read but keeps the stream open. websocket.NetConn
// instead closes the connection, and net/http uses past read deadlines after every
// request to stop its background read, so keep-alive agent traffic needs this.
type wsConn struct {
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	relay  string

	chunks  chan []byte
	readErr error // set before chunks is closed
	pending []byte
	rmu     sync.Mutex
	rd      deadline

	wmu sync.Mutex
	wd  deadline

	done      chan struct{}
	closeOnce sync.Once

	meter *netstats.Meter // the TCP connection's, which counts the bytes
}

// Meter lets a server count this stream's bytes as the service it serves.
func (c *wsConn) Meter() *netstats.Meter { return c.meter }

// maxWrite keeps each WebSocket message small: under the relay's limit, and short enough
// that keystrokes are not queued behind a large frame on a slow link.
const maxWrite = 64 << 10

func newWSConn(ws *websocket.Conn, relayName string, every, wait time.Duration) *wsConn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &wsConn{ws: ws, ctx: ctx, cancel: cancel, relay: relayName, chunks: make(chan []byte, 32),
		rd: makeDeadline(), wd: makeDeadline(), done: make(chan struct{})}
	go c.pump()
	go keepalive(ctx, ws, c, every, wait)
	return c
}

func (c *wsConn) pump() {
	defer close(c.chunks)
	for {
		typ, r, err := c.ws.Reader(c.ctx)
		if err != nil {
			if websocket.CloseStatus(err) == websocket.StatusNormalClosure || c.ctx.Err() != nil {
				err = io.EOF
			}
			c.readErr = err
			return
		}
		if typ != websocket.MessageBinary {
			c.readErr = io.ErrUnexpectedEOF
			c.ws.Close(websocket.StatusUnsupportedData, "binary only")
			return
		}
		b, err := io.ReadAll(r)
		if err != nil {
			c.readErr = err
			return
		}
		if len(b) == 0 {
			continue
		}
		select {
		case c.chunks <- b:
		case <-c.ctx.Done():
			c.readErr = io.EOF
			return
		}
	}
}

func (c *wsConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(c.pending) == 0 {
		select {
		case <-c.done:
			return 0, net.ErrClosed
		case <-c.rd.wait():
			return 0, os.ErrDeadlineExceeded
		default:
		}
		select {
		case b, ok := <-c.chunks:
			if !ok {
				return 0, c.readErr
			}
			c.pending = b
		case <-c.rd.wait():
			return 0, os.ErrDeadlineExceeded
		case <-c.done:
			return 0, net.ErrClosed
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *wsConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	n := 0
	for len(p) > 0 {
		select {
		case <-c.wd.wait():
			return n, os.ErrDeadlineExceeded
		default:
		}
		chunk := p[:min(len(p), maxWrite)]
		ctx := c.ctx
		if t := c.wd.get(); !t.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, t)
			defer cancel()
		}
		if err := c.ws.Write(ctx, websocket.MessageBinary, chunk); err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return n, os.ErrDeadlineExceeded
			}
			return n, err
		}
		n += len(chunk)
		p = p[len(chunk):]
	}
	return n, nil
}

// Close returns at once. The WebSocket close handshake runs in the background because on a
// dead path it would wait seconds for a reply that never comes.
func (c *wsConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		go func() {
			_ = c.ws.Close(websocket.StatusNormalClosure, "")
			c.cancel()
		}()
	})
	return nil
}

// abort drops the connection immediately, for a path that stopped answering pings.
func (c *wsConn) abort() {
	_ = c.ws.CloseNow()
	_ = c.Close()
}

// RelayName reports which relay carries the stream.
func (c *wsConn) RelayName() string { return c.relay }

func (c *wsConn) LocalAddr() net.Addr  { return relayAddr("local") }
func (c *wsConn) RemoteAddr() net.Addr { return relayAddr("covey-relay/" + c.relay) }
func (c *wsConn) SetDeadline(t time.Time) error {
	c.rd.set(t)
	c.wd.set(t)
	return nil
}
func (c *wsConn) SetReadDeadline(t time.Time) error  { c.rd.set(t); return nil }
func (c *wsConn) SetWriteDeadline(t time.Time) error { c.wd.set(t); return nil }

// deadline is a resettable timer whose wait channel closes when it expires
// (the same approach as net.Pipe).
type deadline struct {
	mu     *sync.Mutex
	at     *time.Time
	timer  **time.Timer
	cancel *chan struct{}
}

func makeDeadline() deadline {
	ch := make(chan struct{})
	var t time.Time
	var timer *time.Timer
	return deadline{mu: &sync.Mutex{}, at: &t, timer: &timer, cancel: &ch}
}

func (d deadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if *d.timer != nil && !(*d.timer).Stop() {
		<-*d.cancel // the timer fired and closed it; wait for that
	}
	*d.timer = nil
	closed := isClosed(*d.cancel)
	*d.at = t
	if t.IsZero() {
		if closed {
			*d.cancel = make(chan struct{})
		}
		return
	}
	if dur := time.Until(t); dur > 0 {
		if closed {
			*d.cancel = make(chan struct{})
		}
		ch := *d.cancel
		*d.timer = time.AfterFunc(dur, func() { close(ch) })
		return
	}
	if !closed {
		close(*d.cancel)
	}
}

func (d deadline) wait() chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return *d.cancel
}

func (d deadline) get() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return *d.at
}

func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
