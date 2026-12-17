// Verifies overlay dialing budget, concurrent LAN/overlay race for non-LAN peers, and dial-only retry in peerJSON.
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/storage"
	"covey/internal/transport"
)

func TestDialAgentStreamDirectRacesOverlayWithoutWaitingForLAN(t *testing.T) {
	store, id, dir := openTestDevice(t, "caller")
	_, peer, _ := openTestDevice(t, "hub")
	if err := store.TrustOutbound(peer.ID, "dubai", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordVerifiedEndpoint(peer.ID, "tailnet", "100.100.1.2:8731"); err != nil {
		t.Fatal(err)
	}
	store.RecordPeerContact(peer.ID, "tailnet", "linux", time.Now())

	if !peerHasSavedOverlay(store, peer.ID) {
		t.Fatal("expected peerHasSavedOverlay to report true for saved tailnet endpoint")
	}

	origHeadstart := overlayRaceLANHeadstart
	overlayRaceLANHeadstart = 40 * time.Millisecond
	t.Cleanup(func() { overlayRaceLANHeadstart = origHeadstart })

	var tailnetBudget atomic.Int64
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, ep, use, err := dialAgentStreamDirect(ctx, func(dctx context.Context, _ *auth.Identity, _ *storage.Store, _ transport.Provider, c transport.Candidate) (net.Conn, error) {
		if c.Transport == "tailnet" {
			if dl, ok := dctx.Deadline(); ok {
				tailnetBudget.Store(int64(time.Until(dl)))
			}
			select {
			case <-time.After(60 * time.Millisecond):
			case <-dctx.Done():
				return nil, dctx.Err()
			}
			a, b := net.Pipe()
			_ = b.Close()
			return a, nil
		}
		// Simulate a slow LAN attempt that should never block Tailscale.
		<-dctx.Done()
		return nil, dctx.Err()
	}, store, id, peer.ID, dir, "lo", "127.0.0.1/8", "", "app", "auto", false, "", "")
	if err != nil {
		t.Fatalf("dialAgentStreamDirect failed: %v", err)
	}
	_ = conn.Close()
	elapsed := time.Since(start)
	if use.cand.Transport != "tailnet" || ep != "100.100.1.2:8731" {
		t.Fatalf("expected tailnet 100.100.1.2:8731, got %q %q", use.cand.Transport, ep)
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("overlay waited too long for LAN: %v", elapsed)
	}
	if got := time.Duration(tailnetBudget.Load()); got < 5*time.Second {
		t.Fatalf("tailnet dial budget too short: %v (want >= 5s)", got)
	}
}

func TestDialAgentStreamDirectPrefersFastLANOverOverlay(t *testing.T) {
	store, id, dir := openTestDevice(t, "caller")
	_, peer, _ := openTestDevice(t, "peer")
	if err := store.TrustOutbound(peer.ID, "server", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordVerifiedEndpoint(peer.ID, "tailnet", "100.100.1.2:8731"); err != nil {
		t.Fatal(err)
	}
	// Put a saved LAN endpoint on this subnet so LAN is tried directly.
	if err := store.CacheEndpoint(peer.ID, "lo:127.0.0.1:127.0.0.0/8", "127.0.0.1:8731"); err != nil {
		t.Fatal(err)
	}

	var overlayCalls atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, ep, use, err := dialAgentStreamDirect(ctx, func(dctx context.Context, _ *auth.Identity, _ *storage.Store, _ transport.Provider, c transport.Candidate) (net.Conn, error) {
		if c.Transport == "tailnet" {
			overlayCalls.Add(1)
			return nil, errors.New("should not dial tailnet when LAN wins")
		}
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}, store, id, peer.ID, dir, "lo", "127.0.0.1/8", "", "app", "auto", false, "", "")
	if err != nil {
		t.Fatalf("dialAgentStreamDirect failed: %v", err)
	}
	_ = conn.Close()
	if use.cand.Transport != "lan" || ep != "127.0.0.1:8731" {
		t.Fatalf("expected lan 127.0.0.1:8731, got %q %q", use.cand.Transport, ep)
	}
	if overlayCalls.Load() != 0 {
		t.Fatalf("expected 0 overlay calls when LAN succeeded, got %d", overlayCalls.Load())
	}
}

func TestPeerJSONRetriesOnceOnDialFailureOnly(t *testing.T) {
	_, srvID, _ := openTestDevice(t, "srv")
	_, cliID, _ := openTestDevice(t, "cli")

	var hits atomic.Int32
	var dropAfterDial atomic.Bool
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if dropAfterDial.Load() {
				if hj, ok := w.(http.Hijacker); ok {
					c, _, _ := hj.Hijack()
					if c != nil {
						_ = c.Close()
					}
					return
				}
			}
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"echo": in["k"]})
		}),
	}
	tlsLn := tls.NewListener(ln, srvID.ServerTLS())
	go srv.Serve(tlsLn)
	defer srv.Close()

	// Case 1: first dial fails (no request bytes sent), second dial succeeds -> POST succeeds once.
	var dialAttempts atomic.Int32
	dial := func(ctx context.Context, _ string) (net.Conn, error) {
		if dialAttempts.Add(1) == 1 {
			return nil, errors.New("transient DERP timeout")
		}
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		c := tls.Client(raw, cliID.ClientTLS(srvID.ID))
		if err := c.HandshakeContext(ctx); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out map[string]string
	if err := peerJSON(ctx, dial, srvID.ID, http.MethodPost, "/v1/test", map[string]string{"k": "ok"}, &out); err != nil {
		t.Fatalf("expected dial-only retry to succeed: %v", err)
	}
	if out["echo"] != "ok" || dialAttempts.Load() != 2 || hits.Load() != 1 {
		t.Fatalf("unexpected state: out=%+v dials=%d hits=%d", out, dialAttempts.Load(), hits.Load())
	}

	// Case 2: dial succeeds, server drops connection mid-request -> must NOT retry POST.
	hits.Store(0)
	dialAttempts.Store(0)
	dropAfterDial.Store(true)
	dialAlways := func(ctx context.Context, _ string) (net.Conn, error) {
		dialAttempts.Add(1)
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		c := tls.Client(raw, cliID.ClientTLS(srvID.ID))
		if err := c.HandshakeContext(ctx); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}
	if err := peerJSON(ctx, dialAlways, srvID.ID, http.MethodPost, "/v1/test", map[string]string{"k": "once"}, &out); err == nil {
		t.Fatal("expected error when server drops connection")
	}
	if dialAttempts.Load() != 1 || hits.Load() != 1 {
		t.Fatalf("must not retry after dial succeeded: dials=%d hits=%d", dialAttempts.Load(), hits.Load())
	}
}
