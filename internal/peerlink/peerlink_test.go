package peerlink

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/transport"
)

var testPeer = strings.Repeat("ab", 32)

func TestDescribeLabelsAndTones(t *testing.T) {
	for _, tc := range []struct {
		c            transport.Candidate
		label, tone  string
		network      string
		detailSubstr string
	}{
		{transport.Candidate{Transport: "direct-lan-v1", Endpoint: "192.168.1.5:8731", Interface: "wlan0"}, "LAN", ToneDirect, "wifi", "Direct on Wi-Fi (wlan0) · 192.168.1.5:8731"},
		{transport.Candidate{Transport: "lan", Endpoint: "10.0.0.2:8731", Interface: "ap0"}, "LAN", ToneDirect, "hotspot", "a hotspot (ap0)"},
		{transport.Candidate{Transport: "direct-lan-v1", Interface: "p2p-wlan0-0"}, "LAN", ToneDirect, "wifi_direct", "Wi-Fi Direct"},
		{transport.Candidate{Transport: "lan", Interface: "eth0"}, "LAN", ToneDirect, "ethernet", "Ethernet (eth0)"},
		{transport.Candidate{Transport: "adb", Endpoint: "127.0.0.1:5555"}, "ADB", ToneDirect, "", "ADB"},
		{transport.Candidate{Transport: "tsnet-v1", PathKind: "direct", Endpoint: "100.64.0.2:8731"}, "Tailscale", ToneOverlay, "", "direct between"},
		{transport.Candidate{Transport: "tailscaled-v1", PathKind: "derp", Relay: "fra"}, "DERP", ToneRelayed, "", "DERP relay (fra)"},
		{transport.Candidate{Transport: "tailnet", PathKind: "peer-relay"}, "TS relay", ToneRelayed, "", "peer relay"},
		{transport.Candidate{Transport: "tsnet-v1"}, "Tailscale", ToneOverlay, "", "not known yet"},
		{transport.Candidate{Transport: "wireguard-v1", PathKind: "direct-lan"}, "LAN", ToneDirect, "", "WireGuard peer"},
		{transport.Candidate{Transport: "wireguard-v1", PathKind: "wireguard-kernel"}, "WireGuard", ToneOverlay, "", "WireGuard tunnel"},
		{transport.Candidate{Transport: "wireguard", PathKind: "wireguard-userspace-derp"}, "WG relay", ToneRelayed, "", "through a relay"},
		{transport.Candidate{Transport: "relay", Endpoint: "relay.covey:443"}, "Relay", ToneRelayed, "", "Covey relay"},
	} {
		l := Describe(strings.ToUpper(testPeer), ServiceFiles, tc.c)
		if l.Label != tc.label || l.Tone != tc.tone || l.Network != tc.network || !strings.Contains(l.Detail, tc.detailSubstr) {
			t.Errorf("%+v -> label %q tone %q network %q detail %q", tc.c, l.Label, l.Tone, l.Network, l.Detail)
		}
		if l.Peer != testPeer {
			t.Errorf("peer not lowercased: %q", l.Peer)
		}
	}
	if d := Describe(testPeer, ServiceSSH, transport.Candidate{Transport: "relay", Endpoint: "relay.covey:443"}).Detail; strings.Contains(d, "relay.covey") {
		t.Errorf("relay detail shows the synthetic endpoint: %q", d)
	}
	if d := Describe(testPeer, ServiceSSH, transport.Candidate{Transport: "lan", RTT: 12 * time.Millisecond}).Detail; !strings.HasSuffix(d, "· 12 ms") {
		t.Errorf("rtt missing: %q", d)
	}
}

func TestWriteReadAndValidation(t *testing.T) {
	dir := t.TempDir()
	now := time.UnixMilli(1_000_000)
	l := Describe(testPeer, ServiceFiles, transport.Candidate{Transport: "relay"})
	l.Since, l.Seen, l.Open = now.UnixMilli(), now.UnixMilli(), true
	if err := Write(dir, l); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, "links", testPeer)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("links folder: %v %v", info, err)
	}
	links, err := Read(dir, strings.ToUpper(testPeer), now.Add(time.Second))
	if err != nil || len(links) != 1 || !links[ServiceFiles].Open || links[ServiceFiles].Label != "Relay" {
		t.Fatalf("read back: %+v %v", links, err)
	}
	// A holder that stopped beating reads as closed.
	links, _ = Read(dir, testPeer, now.Add(StaleAfter+time.Second))
	if links[ServiceFiles].Open {
		t.Fatal("stale link still open")
	}
	for _, bad := range []Link{
		{Peer: "../../etc", Service: ServiceFiles},
		{Peer: testPeer, Service: "../x"},
		{Peer: testPeer, Service: "covey"},
	} {
		if Write(dir, bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if _, err := Read(dir, "../x", now); err == nil {
		t.Error("Read accepted an invalid peer")
	}
}

func TestRecorderHoldsRefreshesAndReleases(t *testing.T) {
	dir := t.TempDir()
	clock := time.UnixMilli(5_000_000)
	r := &Recorder{StateDir: dir, Service: ServiceSSH, PID: 77, Now: func() time.Time { return clock }}
	refreshed := make(chan struct{}, 4)
	path := "derp"
	refresh := func(_ context.Context, c transport.Candidate) (transport.Candidate, error) {
		c.PathKind = path
		refreshed <- struct{}{}
		return c, nil
	}
	r.Use(testPeer, transport.Candidate{Transport: "tsnet-v1", Endpoint: "100.64.0.9:8731"}, refresh)
	<-refreshed
	// The first refresh runs in the background; wait for its write.
	deadline := time.Now().Add(2 * time.Second)
	for {
		links, _ := Read(dir, testPeer, clock)
		if links[ServiceSSH].Label == "DERP" || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	links, _ := Read(dir, testPeer, clock)
	if l := links[ServiceSSH]; l.Label != "DERP" || !l.Open || l.PID != 77 {
		t.Fatalf("after first refresh: %+v", l)
	}

	// Tailscale finds a direct path: the next heartbeat shows it, keeping when it connected.
	path = "direct"
	since := links[ServiceSSH].Since
	clock = clock.Add(HeartbeatEvery)
	r.Heartbeat()
	links, _ = Read(dir, testPeer, clock)
	if l := links[ServiceSSH]; l.Label != "Tailscale" || l.Tone != ToneOverlay || l.Since != since || l.Seen != clock.UnixMilli() {
		t.Fatalf("after heartbeat: %+v", l)
	}

	// Another process connects to the same peer: this one stops touching the record.
	other := Describe(testPeer, ServiceSSH, transport.Candidate{Transport: "lan", Interface: "wlan0"})
	other.PID, other.Since, other.Seen, other.Open = 99, clock.UnixMilli(), clock.UnixMilli(), true
	if err := Write(dir, other); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(HeartbeatEvery)
	r.Heartbeat()
	r.Release()
	links, _ = Read(dir, testPeer, clock)
	if l := links[ServiceSSH]; l.PID != 99 || !l.Open || l.Label != "LAN" {
		t.Fatalf("newer record overwritten: %+v", l)
	}
}

func TestRecorderReleaseKeepsLastLinkClosed(t *testing.T) {
	dir := t.TempDir()
	r := &Recorder{StateDir: dir, Service: ServiceFiles, PID: 5}
	r.Use(testPeer, transport.Candidate{Transport: "relay"}, nil)
	r.Release()
	links, _ := Read(dir, testPeer, time.Now())
	if l := links[ServiceFiles]; l.Open || l.Label != "Relay" {
		t.Fatalf("after release: %+v", l)
	}
	// Commands that only probe routes record nothing.
	probe := &Recorder{StateDir: dir, Service: "covey", PID: 6}
	probe.Use(testPeer, transport.Candidate{Transport: "lan"}, nil)
	probe.Release()
	links, _ = Read(dir, testPeer, time.Now())
	if len(links) != 1 || links[ServiceFiles].Label != "Relay" {
		t.Fatalf("probe recorded a link: %+v", links)
	}
	var nilRecorder *Recorder
	nilRecorder.Use(testPeer, transport.Candidate{Transport: "lan"}, nil)
	nilRecorder.Release()
}
