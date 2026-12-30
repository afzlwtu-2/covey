// Tests for the base's side of links: what a handed-over connection may claim, and which addresses of other devices are kept.
package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"covey/internal/links"
	"covey/internal/netstats"
	"covey/protocol"
)

func TestOnlyCoveysTailscaleLinkCarriesTags(t *testing.T) {
	for link, want := range map[string][]string{"tailnet": {"tag:phone"}, "otherlink": nil} {
		q := linkQueue{links.NewQueue(nil)}
		near, far := net.Pipe()
		defer far.Close()
		go q.deliver(near, links.Incoming{Link: link, Tags: []string{"tag:phone"}})
		c, err := q.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if got := q.tags(t.Context(), netstats.Unwrap(c)); !slices.Equal(got, want) {
			t.Errorf("%s: tags %v, want %v", link, got, want)
		}
		if m := netstats.MeterOf(c); m.Transport() != link {
			t.Errorf("%s is counted as %q", link, m.Transport())
		}
		_ = c.Close()
	}
}

func TestIncomingNeedsALinkThatIsOn(t *testing.T) {
	s, _, state := openTestDevice(t, "host")
	if _, err := s.ChangeModules([]string{"relay", "tailnet", "wireguard"}, false, false, 0); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"relay", "tailnet", "otherlink", "lan", "../x"} {
		if linkOn(state, s, id) {
			t.Errorf("%s is on", id)
		}
	}
	if _, err := openLink(context.Background(), "tailnet", linkCall{state: state, store: s}); err == nil {
		t.Error("a link that is off was opened")
	}
}

func TestAddressesOfLinksThatAreNotInstalledAreIgnored(t *testing.T) {
	s, _, state := openTestDevice(t, "host")
	recordPeerLinks(s, state, "someone", &protocol.DeviceCapabilities{Links: map[string][]string{"otherlink": {"1.2.3.4:5"}}})
	if c, err := s.Connection("someone", nil); err == nil && len(c.Links) != 0 {
		t.Fatalf("kept %v", c.Links)
	}
}

func TestTunnelIsPresentWhileItsNodeRuns(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "wireguard")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "control.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !tunnelPresent(state, "wireguard") {
		t.Fatal("Covey's own WireGuard node is not seen")
	}
}
