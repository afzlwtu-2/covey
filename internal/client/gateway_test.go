// Tests that NewGateway retries transient connection drops transparently through the gateway dialer.
package client

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/storage"
	"covey/protocol"
)

func TestGatewayClientRetriesTransientDrop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clientDir := filepath.Join(t.TempDir(), "client")
	serverDir := filepath.Join(t.TempDir(), "server")
	cs, err := storage.Open(clientDir)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	ss, err := storage.Open(serverDir)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	clientID, err := auth.Load(cs, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	serverID, err := auth.Load(ss, "phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", serverID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}

	// Minimal mTLS HTTP server serving /v1/device.
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(rawLn, serverID.ServerTLS())
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/device" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Covey-Version", "1")
				_, _ = w.Write([]byte(`{"id":"` + serverID.ID + `","name":"phone"}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}),
	}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()

	// First dial fails with ECONNRESET (simulating sleeping peer / stale route);
	// second dial succeeds (simulating gateway wake & reconnect).
	var dials atomic.Int32
	cl := NewGateway(clientID, cs, serverID.ID, func(dctx context.Context) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return nil, syscall.ECONNRESET
		}
		var d net.Dialer
		return d.DialContext(dctx, "tcp", rawLn.Addr().String())
	})
	defer cl.Close()

	var dev protocol.Device
	if err := cl.JSON(ctx, "/v1/device", nil, &dev); err != nil {
		t.Fatalf("gateway JSON failed after transient error: %v", err)
	}
	if dev.ID != serverID.ID {
		t.Fatalf("got device ID %q, want %q", dev.ID, serverID.ID)
	}
	if got := dials.Load(); got != 2 {
		t.Fatalf("expected 2 dial attempts (fail then recover), got %d", got)
	}
}
