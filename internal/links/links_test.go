// Tests of the link contract: a dial both ways with ends passed on, refusals, HTTP beside link requests, a link that is started first, and incoming connections.
package links

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"covey/internal/transport"
)

type echo struct{ network string }

func (echo) Status(context.Context) Reply {
	return Reply{State: Running, Endpoints: []string{"here:1"}}
}
func (echo) Probe(_ context.Context, r Request) Reply {
	return Reply{Path: "direct", Direct: true, RTTMillis: 2.5, Relay: r.Options["mode"]}
}
func (echo) Online(_ context.Context, r Request) Reply { return Reply{Online: r.Peer == "up"} }
func (e echo) Dial(_ context.Context, r Request) (net.Conn, Reply) {
	if r.Peer != "up" {
		return nil, Reply{Error: "peer is offline"}
	}
	if r.Network != "" && r.Network != e.network {
		return nil, Reply{NetworkChanged: true}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, Reply{Error: err.Error()}
	}
	go func() {
		defer ln.Close()
		c, err := ln.Accept()
		if err != nil {
			return
		}
		all, _ := io.ReadAll(c) // answers only after the other direction ended
		_, _ = c.Write(append([]byte("got "), all...))
		c.Close()
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, Reply{Error: err.Error()}
	}
	return c, Reply{}
}

func TestLinkContract(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "l.sock")
	var starts atomic.Int32
	start := func(context.Context) error {
		starts.Add(1)
		ln, err := net.Listen("unix", path)
		if err != nil {
			return err
		}
		t.Cleanup(func() { ln.Close() })
		web := Serve(ctx, ln, echo{network: "7"})
		go func() {
			_ = http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "page") }))
		}()
		return nil
	}
	p := &Provider{Link: "echo", Socket: path, Start: start, Options: map[string]string{"mode": "x"}}
	st, err := p.Status(ctx)
	if err != nil || st.State != Running || starts.Load() != 1 {
		t.Fatalf("%+v %v, %d starts", st, err, starts.Load())
	}
	c, err := p.Probe(ctx, transport.Candidate{DeviceID: "up", Endpoint: "a"})
	if err != nil || !c.Direct || c.RTT != 2500*time.Microsecond || c.Relay != "x" || c.Transport != "echo" {
		t.Fatalf("%+v %v", c, err)
	}
	if !p.Online(ctx, "up") || p.Online(ctx, "down") {
		t.Fatal("online")
	}
	conn, err := p.Dial(ctx, transport.Candidate{DeviceID: "up"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err = conn.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(conn); string(got) != "got hello" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
	conn.Close()

	var op *net.OpError
	if _, err = p.Dial(ctx, transport.Candidate{DeviceID: "down"}); !errors.As(err, &op) || op.Op != "dial" {
		t.Fatalf("a refused dial: %v", err)
	}
	p.Network = func() (string, error) { return "8", nil }
	if _, err = p.Dial(ctx, transport.Candidate{DeviceID: "up"}); !errors.Is(err, ErrNetworkChanged) {
		t.Fatalf("another network: %v", err)
	}
	if starts.Load() != 1 {
		t.Fatal("a running link was started again")
	}
	h := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", path) }}}
	res, err := h.Get("http://link/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, _ := io.ReadAll(res.Body); string(body) != "page" {
		t.Fatalf("%q", body)
	}
}

func TestIncoming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	near, far := net.Pipe()
	go func() { _ = Deliver(path, Incoming{Link: "echo", From: "100.64.0.9:44"}, near) }()
	raw, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	c, in, err := AcceptIncoming(raw)
	if err != nil || in.Link != "echo" || c.RemoteAddr().String() != "100.64.0.9:44" {
		t.Fatalf("%+v %v", in, err)
	}
	go func() { _, _ = far.Write([]byte("hi\n")) }()
	if line, err := bufio.NewReader(c).ReadString('\n'); line != "hi\n" || err != nil {
		t.Fatalf("%q %v", line, err)
	}
	c.Close()
	bad, other := net.Pipe()
	go func() { _, _ = other.Write([]byte("GET / HTTP/1.1\r\n")) }()
	if _, _, err = AcceptIncoming(bad); err == nil {
		t.Fatal("a connection without the first line was accepted")
	}
}
