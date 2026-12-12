// Tests that commands started before a network change follow the agent's current LAN.
package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/storage"
	"covey/internal/transport/relay"
)

func TestCurrentLANFollowsAgentAfterNetworkChange(t *testing.T) {
	state := t.TempDir()
	// An address this device still has is kept as given.
	if i, c := currentLAN(state, "lo", "127.0.0.1/8"); i != "lo" || c != "127.0.0.1/8" {
		t.Fatalf("present address changed to %s %s", i, c)
	}
	// A stale address with no agent record and an unknown interface stays (the dial reports it).
	if i, c := currentLAN(state, "covey-none0", "192.0.2.10/24"); i != "covey-none0" || c != "192.0.2.10/24" {
		t.Fatalf("stale address without a record changed to %s %s", i, c)
	}
	// The agent's record replaces a stale address.
	if err := os.WriteFile(filepath.Join(state, liveLANName), []byte(`{"interface":"ap0","cidr":"127.0.0.1/8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if i, c := currentLAN(state, "wlan0", "192.0.2.10/24"); i != "ap0" || c != "127.0.0.1/8" {
		t.Fatalf("stale address not replaced: %s %s", i, c)
	}
	// A record whose address is gone too is not used.
	if err := os.WriteFile(filepath.Join(state, liveLANName), []byte(`{"interface":"ap0","cidr":"198.51.100.7/24"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if i, c := currentLAN(state, "covey-none0", "192.0.2.10/24"); i != "covey-none0" || c != "192.0.2.10/24" {
		t.Fatalf("stale record used: %s %s", i, c)
	}
}

func TestWriteLiveLANSkipsLoopback(t *testing.T) {
	state := t.TempDir()
	writeLiveLAN(state, "wlan0", "10.1.2.3/24")
	if l, ok := readLiveLAN(state); !ok || l.Interface != "wlan0" || l.CIDR != "10.1.2.3/24" {
		t.Fatalf("record = %+v %v", l, ok)
	}
	writeLiveLAN(state, "lo", "127.0.0.1/8")
	if _, ok := readLiveLAN(state); ok {
		t.Fatal("a loopback-only agent left a LAN record")
	}
}

func TestChatProxyDropsConnectionsOnNetworkChange(t *testing.T) {
	lanHooksMu.Lock()
	lanHooks, lanLast = nil, liveLAN{}
	lanHooksMu.Unlock()
	state := t.TempDir()
	remote := make(chan net.Conn, 2)
	p := &peerProxies{state: state, dial: func(context.Context, string) (net.Conn, string, error) {
		a, b := net.Pipe()
		remote <- b
		return a, "10.157.130.46:8731", nil
	}}
	p.followNetwork()
	writeLiveLAN(state, "wlan0", "10.157.130.186/24")
	if _, err := p.dialTracked(context.Background(), "peer"); err != nil {
		t.Fatal(err)
	}
	other := <-remote
	writeLiveLAN(state, "wlan0", "10.157.130.186/24") // same network: kept
	_ = other.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := other.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("connection closed without a network change: %v", err)
	}
	writeLiveLAN(state, "ap0", "10.167.213.159/24")
	_ = other.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := other.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("connection not dropped after the network change: %v", err)
	}
}

func TestChatProxyMovesRelayConnectionsToDirect(t *testing.T) {
	remote := make(chan net.Conn, 4)
	ep := relay.EndpointHost
	directUp := make(chan struct{})
	watched := make(chan bool, 1)
	p := &peerProxies{
		state: t.TempDir(),
		dial: func(context.Context, string) (net.Conn, string, error) {
			a, b := net.Pipe()
			remote <- b
			return a, ep, nil
		},
		upgrade: func(ctx context.Context, peer string, keep func() bool) bool {
			select {
			case <-directUp:
				watched <- keep()
				return true
			case <-ctx.Done():
				return false
			}
		},
	}
	if _, err := p.dialTracked(context.Background(), "peer"); err != nil {
		t.Fatal(err)
	}
	relayEnd := <-remote
	ep = "10.167.213.161:8731"
	if _, err := p.dialTracked(context.Background(), "peer"); err != nil {
		t.Fatal(err)
	}
	directEnd := <-remote
	close(directUp)
	if !<-watched {
		t.Fatal("watcher stopped while a relay connection was open")
	}
	_ = relayEnd.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := relayEnd.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("relay connection kept after a direct route answered: %v", err)
	}
	_ = directEnd.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := directEnd.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("direct connection closed: %v", err)
	}
}

func TestDirectHintGivesDirectALongerHeadStart(t *testing.T) {
	state := t.TempDir()
	peer := strings.Repeat("ab", 32)
	if directRecentlyWorked(state, peer, time.Now()) {
		t.Fatal("hint without a direct route")
	}
	noteDirectWorks(state, peer)
	if !directRecentlyWorked(state, peer, time.Now()) {
		t.Fatal("fresh hint not seen")
	}
	if directRecentlyWorked(state, peer, time.Now().Add(directHintFresh+time.Second)) {
		t.Fatal("stale hint still used")
	}
}

func TestWaitForDirectStopsWhenNotNeeded(t *testing.T) {
	saved, savedSchedule := probeDirect, directProbeSchedule
	defer func() { probeDirect, directProbeSchedule = saved, savedSchedule }()
	directProbeSchedule = []time.Duration{time.Millisecond}
	tries := 0
	probeDirect = func(context.Context, *storage.Store, *auth.Identity, string, string, string, string) bool {
		tries++
		return tries == 3
	}
	state := t.TempDir()
	peer := strings.Repeat("cd", 32)
	lan := func() (string, string) { return "ap0", "10.167.213.159/24" }
	if !waitForDirect(context.Background(), nil, nil, peer, state, lan, nil) || tries != 3 {
		t.Fatalf("waitForDirect tries = %d", tries)
	}
	if !directRecentlyWorked(state, peer, time.Now()) {
		t.Fatal("a direct route found was not noted")
	}
	tries = 0
	if waitForDirect(context.Background(), nil, nil, peer, state, lan, func() bool { return false }) || tries != 0 {
		t.Fatal("kept probing after the relay connections closed")
	}
}
