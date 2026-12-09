package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func pushPolicy(t *testing.T, ctx context.Context, owner *Signer, relays []Endpoint, peers map[string]string, epoch int64) {
	t.Helper()
	doc, err := BuildPolicy(owner.ID, peers, epoch)
	if err != nil {
		t.Fatal(err)
	}
	for name, err := range (&Client{Signer: owner, Fleet: owner.ID, Relays: relays}).PushPolicy(ctx, doc) {
		if err != nil {
			t.Fatalf("push to %s: %v", name, err)
		}
	}
}

func dialRetry(t *testing.T, ctx context.Context, c *Client, target string) net.Conn {
	t.Helper()
	var last error
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		conn, err := c.Dial(ctx, target)
		if err == nil {
			return conn
		}
		last = err
	}
	t.Fatalf("dial %s: %v", target[:12], last)
	return nil
}

func TestJoinGrantDialsOnlyOwner(t *testing.T) {
	owner, trusted, invited := signer(t), signer(t), signer(t)
	ep := startRelay(t, "dxb", owner.ID)
	relays := []Endpoint{ep}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pushPolicy(t, ctx, owner, relays, map[string]string{trusted.ID: ClassTrusted}, 1)
	ol := (&Client{Signer: owner, Fleet: owner.ID, Relays: relays}).Listen(ctx)
	defer ol.Close()
	go echo(ol)
	tl := (&Client{Signer: trusted, Fleet: owner.ID, Relays: relays}).Listen(ctx)
	defer tl.Close()
	go echo(tl)

	doc, sig := SignGrant(owner, time.Now().Add(time.Minute))
	ic := &Client{Signer: invited, Fleet: owner.ID, Relays: relays, Grant: doc, GrantSig: sig}
	conn := dialRetry(t, ctx, ic, owner.ID)
	roundTrip(t, conn, 1024)
	_ = conn.Close()
	if _, err := ic.Dial(ctx, trusted.ID); err == nil || !strings.Contains(err.Error(), "not_approved") {
		t.Fatalf("invited device reached a non-owner device: %v", err)
	}
	if _, f := ic.List(ctx); f["dxb"] == nil {
		t.Fatal("invited device listed devices")
	}
	expired, esig := SignGrant(owner, time.Now().Add(-time.Second))
	if _, err := (&Client{Signer: invited, Fleet: owner.ID, Relays: relays, Grant: expired, GrantSig: esig}).Dial(ctx, owner.ID); err == nil {
		t.Fatal("expired pass accepted")
	}
	forged, fsig := SignGrant(trusted, time.Now().Add(time.Minute))
	if _, err := (&Client{Signer: invited, Fleet: owner.ID, Relays: relays, Grant: forged, GrantSig: fsig}).Dial(ctx, owner.ID); err == nil {
		t.Fatal("pass signed by a non-owner accepted")
	}
}

func TestResolveHostLearnsName(t *testing.T) {
	owner := signer(t)
	addr := freeAddr(t)
	runRelay(t, "sin", owner.ID, addr, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ep, info, err := ResolveHost(ctx, nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Name != "sin" || ep.URL != "ws://"+addr+Path || ep.Fallback != "" || len(info.Fleets) != 1 || info.Fleets[0] != owner.ID {
		t.Fatalf("resolved %+v %+v", ep, info)
	}
	for _, bad := range []string{"", "a b", "user@host", "host/path"} {
		if _, _, err := ResolveHost(ctx, nil, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// A relay restart drops every connection; listeners reconnect and the saved policy holds.
func TestListenerReconnectsAfterRelayRestart(t *testing.T) {
	owner, peer := signer(t), signer(t)
	addr, state := freeAddr(t), t.TempDir()
	stop := runRelay(t, "dxb", owner.ID, addr, state)
	relays := []Endpoint{{Name: "dxb", URL: "ws://" + addr + Path}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pushPolicy(t, ctx, owner, relays, map[string]string{peer.ID: ClassTrusted}, 1)
	// OnConnected reports each control connection (the Android app ends a push wake lock on it).
	connected := make(chan string, 8)
	ol := (&Client{Signer: owner, Fleet: owner.ID, Relays: relays, OnConnected: func(r string) { connected <- r }}).Listen(ctx)
	defer ol.Close()
	go echo(ol)
	pc := &Client{Signer: peer, Fleet: owner.ID, Relays: relays}
	conn := dialRetry(t, ctx, pc, owner.ID)
	roundTrip(t, conn, 1024)
	if r := <-connected; r != "dxb" {
		t.Fatalf("OnConnected reported %q", r)
	}

	stop()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("stream survived a relay restart")
	}
	_ = conn.Close()
	start := time.Now()
	runRelay(t, "dxb", owner.ID, addr, state)
	conn = dialRetry(t, ctx, pc, owner.ID)
	t.Logf("listener back %v after restart", time.Since(start).Round(time.Millisecond))
	roundTrip(t, conn, 1024)
	_ = conn.Close()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal("OnConnected was not called after the relay came back")
	}
}

func TestFailoverWhenOneRelayDies(t *testing.T) {
	owner, peer := signer(t), signer(t)
	a, b := freeAddr(t), freeAddr(t)
	stopA := runRelay(t, "dxb", owner.ID, a, t.TempDir())
	runRelay(t, "sin", owner.ID, b, t.TempDir())
	relays := []Endpoint{{Name: "dxb", URL: "ws://" + a + Path}, {Name: "sin", URL: "ws://" + b + Path}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pushPolicy(t, ctx, owner, relays, map[string]string{peer.ID: ClassTrusted}, 1)
	ol := (&Client{Signer: owner, Fleet: owner.ID, Relays: relays}).Listen(ctx)
	defer ol.Close()
	go echo(ol)
	pc := &Client{Signer: peer, Fleet: owner.ID, Relays: relays}
	_ = dialRetry(t, ctx, pc, owner.ID).Close()
	stopA()
	start := time.Now()
	conn, err := pc.Dial(ctx, owner.ID)
	if err != nil {
		t.Fatalf("dial with one relay down: %v", err)
	}
	t.Logf("failover dial took %v via %s", time.Since(start).Round(time.Millisecond), conn.(*wsConn).RelayName())
	if conn.(*wsConn).RelayName() != "sin" {
		t.Fatal("did not use the surviving relay")
	}
	roundTrip(t, conn, 4096)
	_ = conn.Close()
}

// freezeProxy forwards TCP until frozen, then silently drops everything, like a dead
// mobile path that sends no RST.
type freezeProxy struct {
	ln     net.Listener
	frozen atomic.Bool
}

func newFreezeProxy(t *testing.T, target string) *freezeProxy {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &freezeProxy{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u, err := net.Dial("tcp4", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			pipe := func(dst, src net.Conn) {
				buf := make([]byte, 32<<10)
				for {
					n, err := src.Read(buf)
					if err != nil {
						return
					}
					if !p.frozen.Load() {
						if _, err := dst.Write(buf[:n]); err != nil {
							return
						}
					}
				}
			}
			go pipe(u, c)
			go pipe(c, u)
		}
	}()
	return p
}

// Idle streams survive keepalives; a frozen path is detected on both sides quickly.
func TestKeepaliveAndDeadPathDetection(t *testing.T) {
	fast := func(c *Client) *Client {
		c.PingEvery, c.PingTimeout, c.IdlePingEvery = 200*time.Millisecond, 400*time.Millisecond, 200*time.Millisecond
		return c
	}
	owner, peer := signer(t), signer(t)
	addr := freeAddr(t)
	runRelay(t, "dxb", owner.ID, addr, t.TempDir(), "COVEY_RELAY_PING_MS=200")
	proxy := newFreezeProxy(t, addr)
	direct := []Endpoint{{Name: "dxb", URL: "ws://" + addr + Path}}
	viaProxy := []Endpoint{{Name: "dxb", URL: "ws://" + proxy.ln.Addr().String() + Path}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pushPolicy(t, ctx, owner, direct, map[string]string{peer.ID: ClassTrusted}, 1)

	var mu sync.Mutex
	var ownerSide net.Conn
	ol := fast(&Client{Signer: owner, Fleet: owner.ID, Relays: direct}).Listen(ctx)
	defer ol.Close()
	go func() {
		for {
			c, err := ol.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			ownerSide = c
			mu.Unlock()
			go func() { _, _ = io.Copy(c, c) }()
		}
	}()
	conn := dialRetry(t, ctx, fast(&Client{Signer: peer, Fleet: owner.ID, Relays: viaProxy}), owner.ID)
	defer conn.Close()
	roundTrip(t, conn, 64)
	time.Sleep(2 * time.Second) // ten relay ping intervals with no data
	roundTrip(t, conn, 64)

	proxy.frozen.Store(true)
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err := conn.Read(make([]byte, 1))
	if err == nil || errors.Is(err, errDeadline()) {
		t.Fatalf("frozen path not detected by the dialer within 3 s: %v", err)
	}
	t.Logf("dialer detected the dead path after %v (%v)", time.Since(start).Round(time.Millisecond), err)
	mu.Lock()
	far := ownerSide
	mu.Unlock()
	_ = far.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := far.Read(make([]byte, 1)); err == nil || errors.Is(err, errDeadline()) {
		t.Fatalf("relay did not close the far side of a dead stream: %v", err)
	}
	t.Logf("far side closed after %v", time.Since(start).Round(time.Millisecond))
}

func errDeadline() error { return os.ErrDeadlineExceeded }

func TestManyConcurrentStreams(t *testing.T) {
	owner, peer := signer(t), signer(t)
	ep := startRelay(t, "dxb", owner.ID)
	relays := []Endpoint{ep}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pushPolicy(t, ctx, owner, relays, map[string]string{peer.ID: ClassTrusted}, 1)
	ol := (&Client{Signer: owner, Fleet: owner.ID, Relays: relays}).Listen(ctx)
	defer ol.Close()
	go echo(ol)
	pc := &Client{Signer: peer, Fleet: owner.ID, Relays: relays}
	_ = dialRetry(t, ctx, pc, owner.ID).Close()
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := pc.Dial(ctx, owner.ID)
			if err != nil {
				errs <- err
				return
			}
			defer c.Close()
			roundTrip(t, c, 256<<10)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// Opt-in measurement (COVEY_RELAY_LATENCY=1, ideally with COVEY_RELAY_BIN pointing at a
// release build): echo round trips through a loopback relay, i.e. the relay's own cost.
func TestLoopbackEchoLatency(t *testing.T) {
	if os.Getenv("COVEY_RELAY_LATENCY") == "" {
		t.Skip("set COVEY_RELAY_LATENCY=1")
	}
	owner, peer := signer(t), signer(t)
	ep := startRelay(t, "dxb", owner.ID)
	relays := []Endpoint{ep}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pushPolicy(t, ctx, owner, relays, map[string]string{peer.ID: ClassTrusted}, 1)
	ol := (&Client{Signer: owner, Fleet: owner.ID, Relays: relays}).Listen(ctx)
	defer ol.Close()
	go echo(ol)
	conn := dialRetry(t, ctx, &Client{Signer: peer, Fleet: owner.ID, Relays: relays}, owner.ID)
	defer conn.Close()
	msg, got := make([]byte, 32), make([]byte, 32)
	var samples []time.Duration
	for i := 0; i < 2000; i++ {
		start := time.Now()
		if _, err := conn.Write(msg); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(conn, got); err != nil {
			t.Fatal(err)
		}
		samples = append(samples, time.Since(start))
	}
	slicesSort(samples)
	q := func(p float64) time.Duration { return samples[int(p*float64(len(samples)-1))] }
	t.Logf("32-byte echo via loopback relay, %d samples: p50 %v p95 %v p99 %v max %v",
		len(samples), q(0.5), q(0.95), q(0.99), samples[len(samples)-1])
	payload := make([]byte, 64<<20)
	start := time.Now()
	go func() { _, _ = conn.Write(payload) }()
	if _, err := io.ReadFull(conn, make([]byte, len(payload))); err != nil {
		t.Fatal(err)
	}
	t.Logf("64 MiB echoed in %v: %.0f MiB/s each way", time.Since(start).Round(time.Millisecond), 64/time.Since(start).Seconds())
}

func slicesSort(d []time.Duration) {
	for i := 1; i < len(d); i++ {
		for j := i; j > 0 && d[j] < d[j-1]; j-- {
			d[j], d[j-1] = d[j-1], d[j]
		}
	}
}

// A DNS failure (common right after a mobile network returns) falls back to the last
// addresses that worked for the relay host.
func TestDNSFailureUsesLastGoodAddress(t *testing.T) {
	owner := signer(t)
	addr := freeAddr(t)
	runRelay(t, "dxb", owner.ID, addr, t.TempDir())
	_, port, _ := net.SplitHostPort(addr)
	host := "relay-dns-test.invalid"
	fail := false
	c := &Client{Signer: owner, Fleet: owner.ID,
		Relays: []Endpoint{{Name: "dxb", URL: "ws://" + net.JoinHostPort(host, port) + Path}},
		Resolve: func(context.Context, string) ([]net.IPAddr, error) {
			if fail {
				return nil, errors.New("lookup failed")
			}
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, f := c.List(ctx); len(f) != 0 {
		t.Fatalf("first contact: %v", f)
	}
	fail = true
	if _, f := c.List(ctx); len(f) != 0 {
		t.Fatalf("DNS failure was not bridged by the last good address: %v", f)
	}
}
