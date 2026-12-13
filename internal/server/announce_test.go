// Tests that a paired device's request teaches this agent where the caller's agent listens.
package server

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
)

// After a network change the phone learns the laptop's new address from the laptop's first
// direct request, instead of waiting for mDNS that phone hotspots often drop.
func TestDeviceRequestTeachesCallerEndpoint(t *testing.T) {
	dir := t.TempDir()
	srvStore, err := storage.Open(filepath.Join(dir, "srv"))
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	srvID, _ := auth.Load(srvStore, "phone")
	cliStore, err := storage.Open(filepath.Join(dir, "cli"))
	if err != nil {
		t.Fatal(err)
	}
	defer cliStore.Close()
	cliID, _ := auth.Load(cliStore, "laptop")
	_ = srvStore.TrustOutbound(cliID.ID, "laptop", "paired")
	_ = cliStore.TrustOutbound(srvID.ID, "phone", "paired")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = New(srvStore, srvID, &filesproviders.Registry{}).Serve(ctx, ln) }()
	prov, _ := direct.NewCIDR("lo", "127.0.0.1/8")
	call := func(announce string) {
		client.SetAnnounce(announce)
		defer client.SetAnnounce("")
		cl := client.New(cliID, cliStore, prov, transport.Candidate{DeviceID: srvID.ID, Endpoint: ln.Addr().String(), Transport: prov.ID()})
		defer cl.Close()
		if err := cl.JSON(ctx, "/v1/device", nil, new(protocol.Device)); err != nil {
			t.Fatal(err)
		}
	}
	// An address that is not the connection's source is ignored (a relay, or a lie).
	call("10.9.9.9:8731")
	call("127.0.0.1:8731")
	recs, err := srvStore.EndpointRecords(cliID.ID)
	if err != nil || len(recs) != 1 || recs[0].Endpoint != "127.0.0.1:8731" {
		t.Fatalf("records %+v, %v", recs, err)
	}
}
