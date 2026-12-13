// Tests that recorded links on another network, or that no longer answer, never read as live.
package peerlink

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// On 2026-12-13 session_status kept "LAN · Direct on Wi-Fi · 10.157.130.116:38823" for the
// chat link after both devices had moved to 10.97.233.0/24.
func TestVerifyMarksDeadLinks(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dead, _ := net.Listen("tcp4", "127.0.0.1:0")
	deadEP := dead.Addr().String()
	dead.Close()
	links := map[string]Link{
		ServiceChat:    {Transport: "lan", Endpoint: "10.157.130.116:38823", Label: "LAN", Tone: ToneDirect, Detail: "Direct on Wi-Fi"},
		ServiceFiles:   {Transport: "lan", Endpoint: ln.Addr().String(), Label: "LAN", Tone: ToneDirect, Detail: "Direct"},
		ServiceSSH:     {Transport: "lan", Endpoint: deadEP, Label: "LAN", Tone: ToneDirect, Detail: "Direct"},
		ServiceDesktop: {Transport: "relay", Label: "Relay", Detail: "Relay dxb", Open: true},
	}
	out := Verify(context.Background(), links, netip.MustParsePrefix("127.0.0.0/8"), TCPProbe)
	if l := out[ServiceChat]; l.Live != LiveOtherNetwork || l.Tone != "" || !strings.HasPrefix(l.Label, "Last") {
		t.Fatalf("old-network link: %+v", l)
	}
	if l := out[ServiceFiles]; l.Live != LiveAnswers || l.Label != "LAN" {
		t.Fatalf("reachable link: %+v", l)
	}
	if l := out[ServiceSSH]; l.Live != LiveNoAnswer || l.Tone != "" {
		t.Fatalf("refusing link: %+v", l)
	}
	if l := out[ServiceDesktop]; l.Live != LiveInUse {
		t.Fatalf("held link: %+v", l)
	}
	// No LAN at all: every closed LAN link is on another network.
	out = Verify(context.Background(), map[string]Link{ServiceFiles: links[ServiceFiles]}, netip.Prefix{}, TCPProbe)
	if out[ServiceFiles].Live != LiveOtherNetwork {
		t.Fatalf("without a LAN: %+v", out[ServiceFiles])
	}
}
