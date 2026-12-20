// Regression tests for finding a paired device after a network change: the well-known port,
// subnet filtering of saved endpoints, the gateway guess, the parallel race and its errors.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport/direct"
)

func TestLANListenPortsPreferWellKnown(t *testing.T) {
	if got := lanListenPorts(0, false); len(got) != 2 || got[0] != defaultLANPort || got[1] != 0 {
		t.Fatalf("port 0 must try %d then a random port, got %v", defaultLANPort, got)
	}
	if got := lanListenPorts(9100, false); len(got) != 1 || got[0] != 9100 {
		t.Fatalf("an explicit port is used as given, got %v", got)
	}
}

func TestAndroidPrimaryLoopbackLeavesAppPortFree(t *testing.T) {
	dp, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	primary, err := listenLAN(context.Background(), dp, lanListenPorts(defaultLANPort, true), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	if primary.Addr().(*net.TCPAddr).Port == defaultLANPort {
		t.Fatal("the no-LAN primary listener took the app's loopback port")
	}
}

// The Android main agent used `--port 0`: every rebind took a new random port and left the
// laptop with dead cached ports (five on one IP in two hours on 2026-12-13).
func TestListenLANKeepsPortAcrossRebind(t *testing.T) {
	dp, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()
	ctx := context.Background()
	first, err := listenLAN(ctx, dp, []int{port, 0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Rebinding the same address while the old listener is open: release closes it.
	var released atomic.Bool
	second, err := listenLAN(ctx, dp, []int{port, 0}, func(addr string) bool {
		if addr != first.Addr().String() {
			return false
		}
		released.Store(true)
		return first.Close() == nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if !released.Load() || second.Addr().(*net.TCPAddr).Port != port {
		t.Fatalf("rebind moved from port %d to %s (released=%v)", port, second.Addr(), released.Load())
	}
	// Taken by another program: fall back to a random port rather than fail.
	third, err := listenLAN(ctx, dp, []int{port, 0}, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	if third.Addr().(*net.TCPAddr).Port == port {
		t.Fatal("expected a random port while the well-known one is taken")
	}
}

func newPeerStore(t *testing.T) (*storage.Store, string) {
	t.Helper()
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	peer := strings.Repeat("ab", 32)
	if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)`, peer, "POCO", "paired"); err != nil {
		t.Fatal(err)
	}
	return s, peer
}

// Phase B of 2026-12-13: the laptop joined the phone's own hotspot. Every saved address was
// on the old hotspot (10.157.130.0/24) and mDNS found nothing, so the dial ended with
// "endpoint is not on this LAN". The phone is the laptop's gateway on the new network.
func TestPlanLANAfterSwitchToPhoneHotspot(t *testing.T) {
	s, peer := newPeerStore(t)
	for _, ep := range []string{"10.157.130.116:33255", "10.157.130.116:44431"} {
		if err := s.CacheEndpoint(peer, "wlan0:10.157.130.46:10.157.130.0/24", ep); err != nil {
			t.Fatal(err)
		}
	}
	dp, _ := direct.NewCIDR("wlan0", "10.97.233.161/24")
	plan := planLAN(s, peer, dp, netip.MustParseAddr("10.97.233.172"), "10.157.130.116:38823")
	if want := []string{"10.97.233.172:8731"}; fmt.Sprint(plan.Endpoints) != fmt.Sprint(want) {
		t.Fatalf("endpoints %v, want %v", plan.Endpoints, want)
	}
	if plan.OtherNetworks != 3 || plan.Gateway != "10.97.233.172" {
		t.Fatalf("plan %+v", plan)
	}
	// A saved address on this subnet goes first, then its host and the gateway on 8731.
	if err := s.CacheEndpoint(peer, "agents", "10.97.233.172:38993"); err != nil {
		t.Fatal(err)
	}
	plan = planLAN(s, peer, dp, netip.MustParseAddr("10.97.233.172"))
	if want := []string{"10.97.233.172:38993", "10.97.233.172:8731"}; fmt.Sprint(plan.Endpoints) != fmt.Sprint(want) {
		t.Fatalf("endpoints %v, want %v", plan.Endpoints, want)
	}
	// This device's own address is never a guess.
	plan = planLAN(nil, peer, dp, netip.MustParseAddr("10.97.233.161"))
	if len(plan.Endpoints) != 0 {
		t.Fatalf("guessed own address: %v", plan.Endpoints)
	}
}

func TestRaceEndpointsTakesFirstAnswerAndMDNS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var discarded atomic.Int32
	try := func(ctx context.Context, ep string) (string, error) {
		switch ep {
		case "stale":
			return "", syscall.ECONNREFUSED
		case "slow":
			select {
			case <-time.After(300 * time.Millisecond):
				return "slow-conn", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case "mdns":
			return "mdns-conn", nil
		}
		return "", errors.New("unknown")
	}
	discover := func(context.Context) []string {
		time.Sleep(50 * time.Millisecond)
		return []string{"mdns"}
	}
	start := time.Now()
	v, ep, errs := raceEndpoints(ctx, []string{"stale", "slow"}, discover, try, func(string) { discarded.Add(1) })
	if v != "mdns-conn" || ep != "mdns" {
		t.Fatalf("got %q from %q, errs %v", v, ep, errs)
	}
	if time.Since(start) > 250*time.Millisecond {
		t.Fatalf("waited for the slow endpoint: %v", time.Since(start))
	}
	if len(errs) != 1 || errs[0].Endpoint != "stale" || !isRefused(errs[0].Err) {
		t.Fatalf("errs %v", errs)
	}
	// Nothing answers: every failure is reported, not just the last one.
	_, ep, errs = raceEndpoints(ctx, []string{"stale", "unknown-a", "unknown-b"}, nil, try, nil)
	if ep != "" || len(errs) != 3 {
		t.Fatalf("ep %q errs %v", ep, errs)
	}
}

// End to end on loopback: saved endpoints point to a dead port and another network, mDNS has
// nothing, and the peer's agent listens on the well-known port at the gateway. The dial finds
// it, caches it for this network and forgets the refused port.
func TestConnectRouteFindsPeerAtGatewayAfterNetworkChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gateway := "127.0.0.3"
	ln, err := net.Listen("tcp4", net.JoinHostPort(gateway, fmt.Sprint(defaultLANPort)))
	if err != nil {
		t.Skipf("well-known port unavailable on %s: %v", gateway, err)
	}
	defer ln.Close()

	sd := filepath.Join(t.TempDir(), "server")
	ss, err := storage.Open(sd)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	sid, err := auth.Load(ss, "phone")
	if err != nil {
		t.Fatal(err)
	}
	cd := filepath.Join(t.TempDir(), "client")
	cs, err := storage.Open(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	cid, err := auth.Load(cs, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		s  *storage.Store
		id string
	}{{ss, cid.ID}, {cs, sid.ID}} {
		if _, err := r.s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", r.id, "fixture", "paired"); err != nil {
			t.Fatal(err)
		}
	}
	srv := server.New(ss, sid, &filesproviders.Registry{})
	srv.StateDir = sd
	go srv.Serve(ctx, ln)

	// The old hotspot's address and a port the peer's agent no longer uses.
	_ = cs.CacheEndpoint(sid.ID, "wlan0:10.157.130.46:10.157.130.0/24", "10.157.130.116:33255")
	dead, _ := net.Listen("tcp4", gateway+":0")
	deadEP := dead.Addr().String()
	dead.Close()
	_ = cs.CacheEndpoint(sid.ID, "old", deadEP)
	// Android reports the gateway in its route file (apps cannot read the route table).
	route := `{"selection":"1:lo:127.0.0.1/8:wifi","interface":"lo","cidr":"127.0.0.1/8","kind":"wifi","gateway":"` + gateway + `"}`
	if err := os.WriteFile(filepath.Join(cd, "android-agent-route.json"), []byte(route), 0o600); err != nil {
		t.Fatal(err)
	}
	dp, _ := direct.NewCIDR("lo", "127.0.0.1/8")
	c := &command{state: cs, identity: cid, provider: dp, ctx: ctx, selectedTransport: "lan", stateDir: cd}
	cl, cand, err := c.connect(sid.ID, true)
	if err != nil {
		t.Fatalf("not found at the gateway: %v", err)
	}
	cl.Close()
	if want := ln.Addr().String(); cand.Endpoint != want {
		t.Fatalf("reached %s, want %s", cand.Endpoint, want)
	}
	recs, _ := cs.EndpointRecords(sid.ID)
	var have []string
	for _, r := range recs {
		have = append(have, r.Endpoint)
	}
	got := strings.Join(have, " ")
	if !strings.Contains(got, ln.Addr().String()) || strings.Contains(got, deadEP) {
		t.Fatalf("cache after the dial: %v (want %s kept, %s forgotten)", have, ln.Addr(), deadEP)
	}
	if !strings.Contains(got, "10.157.130.116:33255") {
		t.Fatalf("an address on another network was dropped: %v", have)
	}
}

func TestLANFailureSaysWhatWasTried(t *testing.T) {
	dp, _ := direct.NewCIDR("wlan0", "10.97.233.161/24")
	err := lanFailure(dp, lanPlan{OtherNetworks: 5}, []endpointError{
		{Endpoint: "10.97.233.172:8731", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}},
	}, true)
	msg := err.Error()
	for _, want := range []string{"wlan0 10.97.233.0/24", "10.97.233.172:8731 refused", "5 saved address(es) belong to another network"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("%q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "endpoint is not on this LAN") {
		t.Fatalf("stale-endpoint error leaked: %q", msg)
	}
}

func TestParseRouteGateway(t *testing.T) {
	table := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"wlan0\t00000000\tAC E9 610A\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"wlan0\t00E9610A\t00000000\t0001\t0\t0\t600\t00FFFFFF\t0\t0\t0\n"
	table = strings.ReplaceAll(table, "AC E9 610A", "ACE9610A")
	if got := parseRouteGateway(table, "wlan0"); got.String() != "10.97.233.172" {
		t.Fatalf("gateway %v", got)
	}
	if got := parseRouteGateway(table, "eth0"); got.IsValid() {
		t.Fatalf("no route on eth0, got %v", got)
	}
}
