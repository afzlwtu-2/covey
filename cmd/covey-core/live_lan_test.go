// Tests that commands started before a network change follow the agent's current LAN.
package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	p := &peerProxies{state: state, dial: func(context.Context, string) (net.Conn, error) {
		a, b := net.Pipe()
		remote <- b
		return a, nil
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
