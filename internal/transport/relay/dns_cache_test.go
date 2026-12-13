// Tests that relay addresses survive a new process when DNS fails, and that a network with no
// working DNS or route is reported as having no internet.
package relay

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type mapDNSCache struct {
	mu sync.Mutex
	m  map[string][]net.IPAddr
}

func (c *mapDNSCache) Load(host string) []net.IPAddr {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[host]
}

func (c *mapDNSCache) Save(host string, ips []net.IPAddr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[host] = ips
}

// Every `ssh NAME` is a new process. On 2026-12-13 a phone hotspot's DNS timed out and the
// in-memory last-good addresses were empty, so both relays failed with lookup timeouts.
func TestDNSCacheSurvivesNewProcess(t *testing.T) {
	owner := signer(t)
	addr := freeAddr(t)
	runRelay(t, "dxb", owner.ID, addr, t.TempDir())
	_, port, _ := net.SplitHostPort(addr)
	host := "relay-dns-persist.invalid"
	cache := &mapDNSCache{m: map[string][]net.IPAddr{}}
	ep := []Endpoint{{Name: "dxb", URL: "ws://" + net.JoinHostPort(host, port) + Path}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first := &Client{Signer: owner, Fleet: owner.ID, Relays: ep, DNSCache: cache,
		Resolve: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}}
	if _, f := first.List(ctx); len(f) != 0 {
		t.Fatalf("first contact: %v", f)
	}
	lastGoodIPs.Delete(host) // a new process starts with no memory
	second := &Client{Signer: owner, Fleet: owner.ID, Relays: ep, DNSCache: cache,
		Resolve: func(context.Context, string) ([]net.IPAddr, error) {
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
		}}
	if _, f := second.List(ctx); len(f) != 0 {
		t.Fatalf("saved relay address not used after a DNS timeout: %v", f)
	}
}

func TestDialWithoutInternetSaysSo(t *testing.T) {
	owner := signer(t)
	c := &Client{Signer: owner, Fleet: owner.ID,
		Relays: []Endpoint{
			{Name: "sin", URL: "ws://no-internet-a.invalid" + Path},
			{Name: "dxb", URL: "ws://no-internet-b.invalid" + Path},
		},
		Resolve: func(_ context.Context, host string) ([]net.IPAddr, error) {
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := c.Dial(ctx, strings.Repeat("ab", 32))
	if !errors.Is(err, ErrNoInternet) || !strings.Contains(err.Error(), "relay names do not resolve") {
		t.Fatalf("want a plain no-internet error, got %v", err)
	}
	if strings.Contains(err.Error(), "i/o timeout") {
		t.Fatalf("raw lookup errors leaked into the message: %v", err)
	}
}
