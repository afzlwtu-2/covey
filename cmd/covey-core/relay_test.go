package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/peerlink"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/relay"
	"covey/protocol"
)

func startTestRelay(t *testing.T, fleet string, extra ...string) storage.RelayEndpoint {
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
	cmd := exec.Command(bin, append([]string{"--name", "test", "--fleet", fleet, "--listen", addr}, extra...)...)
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

func TestAndroidStatusUsesLastAuthenticatedHandshakeWithoutDialing(t *testing.T) {
	s, id, state := openTestDevice(t, "laptop")
	_, android, _ := openTestDevice(t, "phone")
	if _, err := s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", android.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	s.RecordPeerContact(android.ID, "lan", "android", at.Add(-time.Minute))
	s.RecordPeerContact(android.ID, "relay", "", at)
	s.RecordPeerContact(android.ID, "lan", "android", at.Add(-time.Second))
	reading, err := readPeerStatus(context.Background(), s, id, android.ID, state, "", "", false)
	if err != nil || reading.Status != "sleeping" || reading.OS != "android" ||
		reading.LastTransport != "relay" || reading.LastHandshakeAt != at.Unix() || reading.Capabilities != nil {
		t.Fatalf("passive Android status: %+v, %v", reading, err)
	}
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

	// Even when a relay answers, passive status must not dial it. A demand
	// check can use the relay and must try the authenticated LAN hint.
	if _, err := readPeerStatus(ctx, ps, peer, owner.ID, peerDir, "lo", "", false); err == nil {
		t.Fatal("passive status fell back to relay")
	}
	status, err := readPeerStatus(ctx, ps, peer, owner.ID, peerDir, "lo", "127.0.0.1/8", true)
	if err != nil || status.Candidate == nil || !status.Direct || status.Endpoint != lan.Addr().String() {
		t.Fatalf("gateway did not use the advertised LAN endpoint: %+v, %v", status, err)
	}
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

	// The route a stream used is recorded for the app's link badge.
	saved := peerlink.Process
	peerlink.Process = &peerlink.Recorder{StateDir: peerDir, Service: peerlink.ServiceSSH, PID: 4242}
	defer func() { peerlink.Process.Release(); peerlink.Process = saved }()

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
	links, err := peerlink.Read(peerDir, owner.ID, time.Now())
	if err != nil || links["ssh"].Label != "Relay" || links["ssh"].Tone != peerlink.ToneRelayed || !links["ssh"].Open {
		t.Fatalf("relay link not recorded: %+v %v", links, err)
	}

	// A direct stream replaces it.
	conn, _, err = dialAgentStream(ctx, func(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
		return p.Dial(ctx, c)
	}, ps, peer, owner.ID, peerDir, "lo", "127.0.0.1/8", "", "auto", "auto", false, "lan", lan.Addr().String())
	if err != nil {
		t.Fatalf("LAN dial: %v", err)
	}
	_ = conn.Close()
	links, _ = peerlink.Read(peerDir, owner.ID, time.Now())
	if l := links["ssh"]; l.Label != "LAN" || l.Tone != peerlink.ToneDirect || l.Endpoint != lan.Addr().String() || l.Interface != "lo" {
		t.Fatalf("direct link not recorded: %+v", l)
	}
	peerlink.Process.Release()
	links, _ = peerlink.Read(peerDir, owner.ID, time.Now())
	if l := links["ssh"]; l.Open || l.Label != "LAN" {
		t.Fatalf("released link still open: %+v", l)
	}
}

func openTestDevice(t *testing.T, name string) (*storage.Store, *auth.Identity, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	s, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	id, err := auth.Load(s, name)
	if err != nil {
		t.Fatal(err)
	}
	return s, id, dir
}

func waitFor(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A brand-new device pairs through the owner's relay with an invitation, waits for the
// owner's approval, and becomes reachable through the relay without any manual relay step.
func TestPairAndEnrollThroughRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	os_, owner, ownerDir := openTestDevice(t, "owner")
	ps, fresh, freshDir := openTestDevice(t, "fresh")
	ep := startTestRelay(t, owner.ID)
	if _, err := os_.SaveRelaySettings(ctx, storage.RelaySettings{Enabled: true, Fleet: owner.ID, Relays: []storage.RelayEndpoint{ep}}); err != nil {
		t.Fatal(err)
	}
	srv := func(s *storage.Store, id *auth.Identity, dir string) func() *server.Server {
		return func() *server.Server {
			v := server.New(s, id, &filesproviders.Registry{})
			v.StateDir = dir
			return v
		}
	}
	go runRelayListenerEvery(ctx, ownerDir, os_, owner, srv(os_, owner, ownerDir), 200*time.Millisecond)

	inv, err := owner.Invite(os_)
	if err != nil {
		t.Fatal(err)
	}
	// This test covers relay enrolment around a manual approval.
	if err := os_.MarkInviteManual(inv.Token); err != nil {
		t.Fatal(err)
	}
	if err := addInvitationRelay(ctx, os_, owner, &inv, ""); err != nil || inv.Relay == nil {
		t.Fatalf("invitation without relay: %v", err)
	}
	var status protocol.PairStatus
	waitFor(t, "pairing request through the relay", 10*time.Second, func() bool {
		status, err = pairViaRelay(ctx, ps, fresh, inv)
		return err == nil
	})
	if status.Status != "pending" {
		t.Fatalf("pair status %+v", status)
	}
	if cfg, _ := ps.RelaySettings(ctx); !cfg.Enabled || cfg.Fleet != owner.ID {
		t.Fatalf("fresh device did not join the relays: %+v", cfg)
	}
	if cfg, _ := os_.RelaySettings(ctx); cfg.Peers[fresh.ID] != "limited" {
		t.Fatalf("invitation class not recorded: %+v", cfg.Peers)
	}

	go runRelayListenerEvery(ctx, freshDir, ps, fresh, srv(ps, fresh, freshDir), 200*time.Millisecond)
	agentStatus := func(dir string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, relayStatusFile))
		return string(raw)
	}
	waitFor(t, "fresh agent waiting for approval", 10*time.Second, func() bool {
		return strings.Contains(agentStatus(freshDir), relay.StatusNotApproved)
	})

	if err := os_.Approve(fresh.ID, nil, time.Hour, 1<<20); err != nil {
		t.Fatal(err)
	}
	// No manual push: the owner agent notices the new pairing and updates the relays.
	waitFor(t, "fresh agent connected after approval", 40*time.Second, func() bool {
		return strings.Contains(agentStatus(freshDir), `"test":"connected"`)
	})

	rp, ok := relayProvider(ps, fresh)
	if !ok {
		t.Fatal("fresh relay provider")
	}
	fc := client.New(fresh, ps, rp, transport.Candidate{DeviceID: owner.ID, Endpoint: relay.EndpointHost, Transport: relay.ID})
	if err := fc.FinishPair(ctx); err != nil {
		t.Fatalf("finish pairing through the relay: %v", err)
	}
	fc.Close()
	op, _ := relayProvider(os_, owner)
	oc := client.New(owner, os_, op, transport.Candidate{DeviceID: fresh.ID, Endpoint: relay.EndpointHost, Transport: relay.ID})
	defer oc.Close()
	var device protocol.Device
	waitFor(t, "owner reaching the new device", 10*time.Second, func() bool {
		return oc.JSON(ctx, "/v1/device", nil, &device) == nil && device.ID == fresh.ID
	})
}

func TestRelayRouteEndpointMatchesTheRelayPackage(t *testing.T) {
	if storage.RelayRouteEndpoint != relay.EndpointHost {
		t.Fatalf("storage %q and relay %q disagree", storage.RelayRouteEndpoint, relay.EndpointHost)
	}
}

func TestRefusedOwnerSetupIsNotKept(t *testing.T) {
	cases := []struct {
		name    string
		results map[string]string
		refused bool
	}{
		{"every relay refused", map[string]string{"dxb": "relay dxb: auth", "sin": "relay sin: auth"}, true},
		{"one unreachable", map[string]string{"dxb": "relay dxb: auth", "sin": "dial tcp: i/o timeout"}, false},
		{"all unreachable", map[string]string{"dxb": "dial tcp: i/o timeout"}, false},
		{"no result", map[string]string{}, false},
	}
	for _, c := range cases {
		if got := relaysRefusedOwner(c.results); got != c.refused {
			t.Errorf("%s: refused=%v, want %v", c.name, got, c.refused)
		}
	}
}
