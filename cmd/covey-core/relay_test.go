package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"devicebridge/internal/auth"
	"devicebridge/internal/client"
	"devicebridge/internal/filesproviders"
	"devicebridge/internal/server"
	"devicebridge/internal/storage"
	"devicebridge/internal/transport"
	"devicebridge/internal/transport/relay"
	"devicebridge/protocol"
)

func startTestRelay(t *testing.T, fleet string) storage.RelayEndpoint {
	t.Helper()
	bin := os.Getenv("COVEY_RELAY_BIN")
	if bin == "" {
		bin = filepath.Join("..", "..", "relay", "target", "debug", "covey-relay")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skip("covey-relay not built; run `cargo build` in relay/")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cmd := exec.Command(bin, "--name", "test", "--fleet", fleet, "--listen", addr)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp4", addr); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return storage.RelayEndpoint{Name: "test", URL: "ws://" + addr + relay.Path}
}

// The owner's agent is reachable only through the relay; the peer then learns and
// verifies the owner's LAN listener so later connections can skip the relay.
func TestAgentOverRelayAndLANLearning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ownerDir := filepath.Join(t.TempDir(), "owner")
	os_, err := storage.Open(ownerDir)
	if err != nil {
		t.Fatal(err)
	}
	defer os_.Close()
	owner, err := auth.Load(os_, "owner")
	if err != nil {
		t.Fatal(err)
	}
	peerDir := filepath.Join(t.TempDir(), "peer")
	ps, err := storage.Open(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	peer, err := auth.Load(ps, "peer")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		s  *storage.Store
		id string
	}{{os_, peer.ID}, {ps, owner.ID}} {
		if _, err = r.s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", r.id, "fixture", "paired"); err != nil {
			t.Fatal(err)
		}
	}
	ep := startTestRelay(t, owner.ID)

	if _, err = os_.SaveRelaySettings(ctx, storage.RelaySettings{Enabled: true, Fleet: owner.ID,
		Relays: []storage.RelayEndpoint{ep}, Peers: map[string]string{peer.ID: "trusted"}}); err != nil {
		t.Fatal(err)
	}
	if res, err := pushRelayPolicy(ctx, os_, owner); err != nil {
		t.Fatalf("push policy: %v %v", err, res)
	}
	if _, err = ps.SaveRelaySettings(ctx, storage.RelaySettings{Enabled: true, Fleet: owner.ID,
		Relays: []storage.RelayEndpoint{ep}}); err != nil {
		t.Fatal(err)
	}

	// Owner agent: a LAN listener (not known to the peer) plus the relay listener.
	lan, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lan.Close()
	newSrv := func() *server.Server {
		srv := server.New(os_, owner, &filesproviders.Registry{})
		srv.StateDir = ownerDir
		srv.Capabilities = func(context.Context) *protocol.DeviceCapabilities {
			return &protocol.DeviceCapabilities{LANEndpoints: []string{lan.Addr().String()}}
		}
		return srv
	}
	go func() { _ = newSrv().Serve(ctx, lan) }()
	go runRelayListener(ctx, ownerDir, os_, owner, newSrv)

	rp, ok := relayProvider(ps, peer)
	if !ok {
		t.Fatal("peer relay provider unavailable")
	}
	var device protocol.Device
	deadline := time.Now().Add(10 * time.Second)
	for {
		rc := client.New(peer, ps, rp, transport.Candidate{DeviceID: owner.ID, Endpoint: relay.EndpointHost, Transport: relay.ID})
		err = rc.JSON(ctx, "/v1/device", nil, &device)
		rc.Close()
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || device.ID != owner.ID {
		t.Fatalf("agent over relay: %v (%s)", err, device.ID)
	}
	if device.Capabilities == nil || len(device.Capabilities.LANEndpoints) != 1 {
		t.Fatalf("LAN endpoints not reported: %+v", device.Capabilities)
	}

	learnLANViaRelay(ps, peer, rp, owner.ID, "lo", "127.0.0.1/8")
	recs, err := ps.EndpointRecords(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range recs {
		found = found || r.Endpoint == lan.Addr().String()
	}
	if !found {
		t.Fatalf("LAN endpoint not learned: %+v", recs)
	}

	// The race picks a stream; with the learned LAN endpoint the direct path is usable too.
	conn, via, err := dialAgentStream(ctx, func(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
		return p.Dial(ctx, c)
	}, ps, peer, owner.ID, peerDir, "lo", "127.0.0.1/8", "", "auto", "auto", false, "relay", "")
	if err != nil {
		t.Fatalf("relay-preferred dial: %v", err)
	}
	_ = conn.Close()
	if via != relay.EndpointHost {
		t.Fatalf("relay-preferred dial used %q", via)
	}
}
