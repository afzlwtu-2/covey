// Tests that a relay dial never follows a carrier filter's redirect to its block page and closes the refused connection instead of pooling it for the life of the process.
package relay

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// On 2026-12-19 Jazz mobile data answered ws://RELAY:80 with a redirect to its block page;
// the agent followed it and kept 32 connections to the block page open.
func TestRelayDialRefusesRedirectAndClosesConnection(t *testing.T) {
	var blockHits atomic.Int32
	block := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blockHits.Add(1)
		http.Error(w, "gone", http.StatusGone)
	}))
	defer block.Close()
	var closed atomic.Int32
	filter := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, block.URL+"/blocked", http.StatusFound)
	}))
	filter.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateClosed {
			closed.Add(1)
		}
	}
	filter.Start()
	defer filter.Close()

	owner := signer(t)
	c := &Client{Signer: owner, Fleet: owner.ID,
		Relays: []Endpoint{{Name: "dxb", URL: "ws://" + strings.TrimPrefix(filter.URL, "http://") + Path}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, fails := c.List(ctx); len(fails) == 0 {
		t.Fatal("a redirect was accepted as a relay")
	}
	if n := blockHits.Load(); n != 0 {
		t.Fatalf("followed the redirect to the block page %d times", n)
	}
	deadline := time.Now().Add(3 * time.Second)
	for closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if closed.Load() == 0 {
		t.Fatal("the refused connection was kept open")
	}
}
