package relay

import (
	"bufio"
	"bytes"
	"context"
	"covey/internal/relayserver"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func testCert(t *testing.T) tls.Certificate {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Covey"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func signer(t *testing.T) *Signer {
	t.Helper()
	s, err := NewSigner(testCert(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// relayBinary is the relay program to test against: COVEY_RELAY_BIN (for example the Rust
// covey-relay, or a script that runs `covey-core relay-serve`), or "" for the Go relay
// in this process.
func relayBinary(t *testing.T) string {
	return os.Getenv("COVEY_RELAY_BIN")
}

// startRelayProgram runs a relay with the relay command line and env (NAME=VALUE), either
// as COVEY_RELAY_BIN or in process; the returned function stops it.
func startRelayProgram(t *testing.T, args []string, env ...string) func() {
	t.Helper()
	if bin := relayBinary(t); bin != "" {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), env...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stopped := false
		stop := func() {
			if !stopped {
				stopped = true
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}
		t.Cleanup(stop)
		return stop
	}
	pingMS := ""
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "COVEY_RELAY_PING_MS="); ok {
			pingMS = v
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- relayserver.Main(ctx, args, pingMS, "test", t.Logf, nil) }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}
	t.Cleanup(stop)
	return stop
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// runRelay starts a relay; the returned function stops it.
func runRelay(t *testing.T, name, fleet, addr, state string, env ...string) func() {
	t.Helper()
	stop := startRelayProgram(t, []string{"--name", name, "--fleet", fleet, "--listen", addr, "--state", state}, env...)
	for i := 0; i < 200; i++ {
		if c, err := net.Dial("tcp4", addr); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return stop
}

func startRelay(t *testing.T, name, fleet string) Endpoint {
	t.Helper()
	addr := freeAddr(t)
	runRelay(t, name, fleet, addr, t.TempDir())
	return Endpoint{Name: name, URL: "ws://" + addr + Path}
}

func echo(l *Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
	}
}

func roundTrip(t *testing.T, c net.Conn, size int) {
	t.Helper()
	payload := make([]byte, size)
	_, _ = rand.Read(payload)
	go func() { _, _ = c.Write(payload) }()
	got := make([]byte, size)
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("echo mismatch")
	}
}

func waitOnline(t *testing.T, c *Client, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		peers, _ := c.List(context.Background())
		for _, p := range peers {
			if p.ID == id {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never appeared online", id[:12])
}

func TestRelayPolicyStreamsAndVisibility(t *testing.T) {
	owner, trusted, limited, stranger := signer(t), signer(t), signer(t), signer(t)
	dxb := startRelay(t, "dxb", owner.ID)
	sin := startRelay(t, "sin", owner.ID)
	relays := []Endpoint{dxb, sin}
	client := func(s *Signer, parked int) *Client {
		return &Client{Signer: s, Fleet: owner.ID, Relays: relays, Parked: parked}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Before a policy only the owner may connect.
	if _, err := client(trusted, 0).Dial(ctx, owner.ID); err == nil {
		t.Fatal("unapproved device dialed before policy")
	}
	doc, err := BuildPolicy(owner.ID, map[string]string{trusted.ID: ClassTrusted, limited.ID: ClassLimited}, 10)
	if err != nil {
		t.Fatal(err)
	}
	for name, err := range client(owner, 0).PushPolicy(ctx, doc) {
		if err != nil {
			t.Fatalf("push policy to %s: %v", name, err)
		}
	}
	stale, _ := BuildPolicy(owner.ID, map[string]string{}, 9)
	for _, err := range client(owner, 0).PushPolicy(ctx, stale) {
		var se *ServerError
		if !errors.As(err, &se) || se.Code != "stale" {
			t.Fatalf("stale policy accepted or wrong error: %v", err)
		}
	}
	if errs := client(trusted, 0).PushPolicy(ctx, doc); errs["dxb"] == nil {
		t.Fatal("non-owner pushed a policy")
	}

	ownerL := client(owner, 0).Listen(ctx)
	defer ownerL.Close()
	go echo(ownerL)
	// The trusted device listens without parked connections to exercise the accept path.
	trustedL := client(trusted, -1).Listen(ctx)
	defer trustedL.Close()
	go echo(trustedL)
	waitOnline(t, client(trusted, 0), owner.ID)
	waitOnline(t, client(owner, 0), trusted.ID)

	t.Run("parked path and large transfer", func(t *testing.T) {
		c, err := client(trusted, 0).Dial(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		roundTrip(t, c, 8<<20)
	})
	t.Run("accept path", func(t *testing.T) {
		c, err := client(owner, 0).Dial(ctx, trusted.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		roundTrip(t, c, 4096)
	})
	t.Run("limited device sees and dials only the owner", func(t *testing.T) {
		lc := client(limited, 0)
		peers, failures := lc.List(ctx)
		if len(failures) != 0 {
			t.Fatal(failures)
		}
		if len(peers) != 1 || peers[0].ID != owner.ID || len(peers[0].Relay) != 2 {
			t.Fatalf("limited device saw %+v", peers)
		}
		if _, err := lc.Dial(ctx, trusted.ID); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("limited dialed trusted device: %v", err)
		}
		c, err := lc.Dial(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		roundTrip(t, c, 1024)
		_ = c.Close()
	})
	t.Run("unknown device is rejected and learns nothing", func(t *testing.T) {
		_, err := client(stranger, 0).Dial(ctx, owner.ID)
		if !strings.Contains(fmt.Sprint(err), "not_approved") {
			t.Fatalf("stranger got %v", err)
		}
		if _, err := client(trusted, 0).Dial(ctx, stranger.ID); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("dial to unknown device: %v", err)
		}
	})
	t.Run("removed device loses access", func(t *testing.T) {
		doc, _ := BuildPolicy(owner.ID, map[string]string{trusted.ID: ClassTrusted}, 11)
		for name, err := range client(owner, 0).PushPolicy(ctx, doc) {
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if _, err := client(limited, 0).Dial(ctx, owner.ID); err == nil {
			t.Fatal("revoked device still dials")
		}
	})
	t.Run("one relay down", func(t *testing.T) {
		c := &Client{Signer: trusted, Fleet: owner.ID, Relays: []Endpoint{{Name: "dead", URL: "ws://127.0.0.1:1" + Path}, dxb}}
		conn, err := c.Dial(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		roundTrip(t, conn, 1024)
		_ = conn.Close()
	})
}

func TestBuildPolicyRejectsUnknownClass(t *testing.T) {
	if _, err := BuildPolicy(strings.Repeat("a", 64), map[string]string{strings.Repeat("b", 64): "admin"}, 1); err == nil {
		t.Fatal("unknown class accepted")
	}
}

// net/http sets past read deadlines between keep-alive requests; the stream must survive.
func TestRelayStreamKeepAliveHTTP(t *testing.T) {
	owner, peer := signer(t), signer(t)
	ep := startRelay(t, "dxb", owner.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	oc := &Client{Signer: owner, Fleet: owner.ID, Relays: []Endpoint{ep}}
	doc, _ := BuildPolicy(owner.ID, map[string]string{peer.ID: ClassTrusted}, 1)
	if errs := oc.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}
	l := oc.Listen(ctx)
	defer l.Close()
	srv := &http.Server{ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	pc := &Client{Signer: peer, Fleet: owner.ID, Relays: []Endpoint{ep}}
	var conn net.Conn
	var err error
	for i := 0; i < 50; i++ {
		if conn, err = pc.Dial(ctx, owner.ID); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)
	for i := 0; i < 5; i++ {
		if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: relay.covey\r\n\r\n"); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("response %d: %v", i, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(b) != "ok" {
			t.Fatalf("response %d body %q", i, b)
		}
	}
}

func TestRelayFallbackURL(t *testing.T) {
	owner := signer(t)
	ep := startRelay(t, "dxb", owner.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := &Client{Signer: owner, Fleet: owner.ID, Relays: []Endpoint{{Name: "dxb", URL: "ws://127.0.0.1:1" + Path, Fallback: ep.URL}}}
	if _, failures := c.List(ctx); len(failures) != 0 {
		t.Fatalf("fallback not used: %v", failures)
	}
	if got := c.urls(c.Relays[0]); got[0] != ep.URL {
		t.Fatalf("fallback not preferred after primary failure: %v", got)
	}
}

// Any owner may name another owner, and a second owner may take the first one out. Each
// reads the policy before changing it, so neither discards the other's approvals.
func TestSeveralOwnersShareThePolicy(t *testing.T) {
	a, b, device, stranger := signer(t), signer(t), signer(t), signer(t)
	ep := startRelay(t, "dxb", a.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ac := &Client{Signer: a, Fleet: a.ID, Relays: []Endpoint{ep}}
	bc := &Client{Signer: b, Fleet: a.ID, Relays: []Endpoint{ep}}
	dc := &Client{Signer: device, Fleet: a.ID, Relays: []Endpoint{ep}}
	sc := &Client{Signer: stranger, Fleet: a.ID, Relays: []Endpoint{ep}}

	// Before it is named, b cannot read or sign anything.
	if _, errs := bc.PolicyState(ctx); errs["dxb"] == nil {
		t.Fatal("a device that is not an owner read the policy")
	}
	doc, _ := BuildPolicyFor(a.ID, []string{a.ID}, map[string]string{device.ID: ClassLimited}, 1)
	if errs := ac.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}
	doc, _ = BuildPolicyFor(a.ID, []string{a.ID, b.ID}, map[string]string{device.ID: ClassLimited}, 2)
	if errs := ac.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}

	st, errs := bc.PolicyState(ctx)
	if errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}
	if len(st.Owners) != 2 || st.Classes()[device.ID] != ClassLimited {
		t.Fatalf("b reads %+v", st)
	}
	// b approves a stranger on top of what a approved, then a sees both.
	next := st.Classes()
	next[stranger.ID] = ClassLimited
	doc, _ = BuildPolicyFor(a.ID, st.Owners, next, 3)
	if errs := bc.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}
	if st, _ = ac.PolicyState(ctx); len(st.Classes()) != 2 {
		t.Fatalf("a reads %+v", st)
	}
	// An approved device cannot sign, and a limited device sees both owners but not others.
	if errs := dc.PushPolicy(ctx, doc); errs["dxb"] == nil {
		t.Fatal("a limited device signed a policy")
	}
	if peers, _ := ac.List(ctx); len(peers) != 0 {
		t.Fatalf("nobody listens yet, got %v", peers)
	}

	// b removes a. a is an ordinary stranger from then on and cannot sign again.
	doc, _ = BuildPolicyFor(a.ID, []string{b.ID}, st.Classes(), 4)
	if errs := bc.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}
	doc, _ = BuildPolicyFor(a.ID, []string{a.ID}, map[string]string{}, 5)
	if errs := ac.PushPolicy(ctx, doc); errs["dxb"] == nil {
		t.Fatal("a removed owner still signed a policy")
	}
	if _, errs := ac.PolicyState(ctx); errs["dxb"] == nil {
		t.Fatal("a removed owner still read the policy")
	}
	// The relay never leaves a fleet without an owner: b cannot drop itself.
	doc, _ = BuildPolicyFor(a.ID, []string{a.ID}, map[string]string{}, 6)
	if errs := bc.PushPolicy(ctx, doc); errs["dxb"] == nil {
		t.Fatal("a policy locked its own signer out")
	}
	_ = sc
}

// The saved policy keeps the owners through a relay restart.
func TestOwnersSurviveRelayRestart(t *testing.T) {
	a, b := signer(t), signer(t)
	addr, state := freeAddr(t), t.TempDir()
	stop := runRelay(t, "dxb", a.ID, addr, state)
	ep := Endpoint{Name: "dxb", URL: "ws://" + addr + Path}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ac := &Client{Signer: a, Fleet: a.ID, Relays: []Endpoint{ep}}
	doc, _ := BuildPolicyFor(a.ID, []string{a.ID, b.ID}, map[string]string{}, 1)
	if errs := ac.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}
	stop()
	runRelay(t, "dxb", a.ID, addr, state)
	bc := &Client{Signer: b, Fleet: a.ID, Relays: []Endpoint{ep}}
	st, errs := bc.PolicyState(ctx)
	if errs["dxb"] != nil || len(st.Owners) != 2 {
		t.Fatalf("after restart: %+v %v", st, errs)
	}
}
