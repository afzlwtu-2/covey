package integration

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/protocol"
)

// A device paired outside a relay invitation learns the relays only from their owner,
// and a device that uses another owner's relays keeps them.
func TestRelayOwnerOffersRelaysToAPairedDevice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ls, laptop := open(t, "laptop")
	ps, phone := open(t, "phone")
	xs, tablet := open(t, "tablet")
	pair := func(s *storage.Store, id, name string) {
		if _, err := s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,'paired',0)", id, name); err != nil {
			t.Fatal(err)
		}
	}
	pair(ps, laptop.ID, "laptop")
	pair(ps, tablet.ID, "tablet")
	pair(ls, phone.ID, "phone")
	pair(xs, phone.ID, "phone")
	h := httptest.NewUnstartedServer(server.New(ps, phone, &filesproviders.Registry{}).Handler())
	h.TLS = phone.ServerTLS()
	h.StartTLS()
	t.Cleanup(h.Close)
	addr := strings.TrimPrefix(h.URL, "https://")
	dial := func(from *auth.Identity, fs *storage.Store) *client.Client {
		c := client.New(from, fs, &fakeTransport{address: addr}, transport.Candidate{DeviceID: phone.ID, Endpoint: addr})
		t.Cleanup(c.Close)
		return c
	}
	relays := []protocol.RelayEndpoint{{Name: "dxb", URL: "ws://relay.example/.covey-relay/v1/ws", Fallback: "wss://relay.example/.covey-relay/v1/ws"}}
	device := func(c *client.Client) protocol.Device {
		var d protocol.Device
		if err := c.JSON(ctx, "/v1/device", nil, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	owner := dial(laptop, ls)
	if d := device(owner); !slices.Contains(d.Features, protocol.RelayOfferFeature) || (d.Capabilities != nil && d.Capabilities.RelayFleet != "") {
		t.Fatalf("phone without relays reported %+v", d.Capabilities)
	}

	// Another paired device cannot point the phone at relays in the owner's name.
	if _, err := dial(tablet, xs).OfferRelays(ctx, protocol.RelayOffer{Fleet: laptop.ID, Relays: relays}); err == nil {
		t.Fatal("a non-owner offered relays")
	}
	if cfg, _ := ps.RelaySettings(ctx); cfg.Fleet != "" {
		t.Fatalf("non-owner offer saved %+v", cfg)
	}

	res, err := owner.OfferRelays(ctx, protocol.RelayOffer{Fleet: laptop.ID, Relays: relays})
	if err != nil || res.Status != "joined" {
		t.Fatalf("owner offer: %+v %v", res, err)
	}
	cfg, _ := ps.RelaySettings(ctx)
	if !cfg.Enabled || cfg.Fleet != laptop.ID || len(cfg.Relays) != 1 {
		t.Fatalf("phone relays after the offer: %+v", cfg)
	}
	if d := device(owner); d.Capabilities == nil || d.Capabilities.RelayFleet != laptop.ID {
		t.Fatalf("phone does not report the owner's relays: %+v", d.Capabilities)
	}

	// Turning relays off on the phone sticks: a later offer only adds relays.
	cfg.Enabled = false
	if _, err = ps.SaveRelaySettings(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	more := append(slices.Clone(relays), protocol.RelayEndpoint{Name: "sin", URL: "ws://relay2.example/.covey-relay/v1/ws"})
	if res, err = owner.OfferRelays(ctx, protocol.RelayOffer{Fleet: laptop.ID, Relays: more}); err != nil || res.Status != "updated" {
		t.Fatalf("second offer: %+v %v", res, err)
	}
	if cfg, _ = ps.RelaySettings(ctx); cfg.Enabled || len(cfg.Relays) != 2 {
		t.Fatalf("second offer changed the phone's choice: %+v", cfg)
	}

	// A device of another owner keeps that owner's relays.
	if _, err = dial(tablet, xs).OfferRelays(ctx, protocol.RelayOffer{Fleet: tablet.ID, Relays: relays}); err == nil {
		t.Fatal("another owner replaced the phone's relays")
	}
	if cfg, _ = ps.RelaySettings(ctx); cfg.Fleet != laptop.ID {
		t.Fatalf("phone switched owners: %+v", cfg)
	}
}
