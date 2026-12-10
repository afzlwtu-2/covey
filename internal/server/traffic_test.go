// Tests that the server counts each request's bytes, response included, under that request's service.
package server

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/netstats"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
)

func TestRequestBytesCountUnderTheirService(t *testing.T) {
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
		store, err := storage.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		id, err := auth.Load(store, name)
		if err != nil {
			t.Fatal(err)
		}
		return store, id
	}
	receiver, receiverID := open("receiver")
	sender, senderID := open("sender")
	_ = sender.TrustOutbound(receiverID.ID, "receiver", "paired")
	_ = receiver.TrustOutbound(senderID.ID, "sender", "paired")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// A made-up link: loopback connections are otherwise never counted.
	link := "traffic-test-" + filepath.Base(root)
	metered := &netstats.Listener{Listener: ln, Key: netstats.Key{Transport: netstats.TransportLAN, Link: link}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = New(receiver, receiverID, &filesproviders.Registry{}).Serve(ctx, metered) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	cl := client.New(senderID, sender, provider, transport.Candidate{DeviceID: receiverID.ID, Endpoint: ln.Addr().String()})
	defer cl.Close()
	var roots any
	_ = cl.JSON(ctx, "/v1/files/roots", nil, &roots)
	for _, a := range netstats.Activities() {
		if a.Service == netstats.ServiceFiles {
			t.Fatalf("finished request still active: %+v", a)
		}
	}
	cl.Close()
	var files, covey netstats.Record
	deadline := time.Now().Add(2 * time.Second)
	for files.Tx == 0 && time.Now().Before(deadline) {
		for _, r := range netstats.Records() {
			if r.Link == link && r.Service == netstats.ServiceFiles {
				files = r
			}
			if r.Link == link && r.Service == netstats.ServiceCovey {
				covey = r
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The request line arrives before its path is known, so only the response is sure to be files.
	if files.Tx == 0 {
		t.Fatalf("files request not counted as files: files=%+v covey=%+v", files, covey)
	}
}
