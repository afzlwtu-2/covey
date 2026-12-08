// Tests POST /v1/alerts: pairing, the text permission, the receive switch and repeats.
package server

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/alerts"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
)

func TestAlertDelivery(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDevice := func(name string) (*storage.Store, *auth.Identity) {
		t.Helper()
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
	receiver, receiverID := makeDevice("receiver")
	sender, senderID := makeDevice("sender")
	if err := sender.TrustOutbound(receiverID.ID, "receiver", "paired"); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state := filepath.Join(root, "receiver")
	var got []alerts.Alert
	srv := New(receiver, receiverID, &filesproviders.Registry{})
	srv.Alerts = func(_ context.Context, a alerts.Alert) (bool, error) {
		got = append(got, a)
		return alerts.Receive(state, a)
	}
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	cl := client.New(senderID, sender, provider, transport.Candidate{DeviceID: receiverID.ID, Endpoint: listener.Addr().String()})
	defer cl.Close()
	alert := alerts.Alert{ID: alerts.NewID(), Title: "Claude needs your approval", Kind: "approval", From: "spoofed", FromID: "spoofed"}
	post := func(want string) map[string]string {
		t.Helper()
		var reply map[string]string
		err := cl.PostJSON(ctx, alerts.Path, alert, &reply)
		if want == "" && err != nil {
			t.Fatalf("delivery failed: %v", err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("wanted %s, got %v", want, err)
		}
		return reply
	}
	post("unpaired_device")
	if err := receiver.TrustOutbound(senderID.ID, "sender", "paired"); err != nil {
		t.Fatal(err)
	}
	if r := post(""); r["status"] != "delivered" {
		t.Fatalf("%v", r)
	}
	if r := post(""); r["status"] != "duplicate" {
		t.Fatalf("%v", r)
	}
	if len(got) != 2 || got[0].FromID != senderID.ID || got[0].From != "sender" {
		t.Fatalf("sender not taken from mTLS: %+v", got)
	}
	// A device whose explicit grant leaves out text cannot send alerts.
	if _, err := receiver.SetPeerAccess(ctx, senderID.ID, []string{"files:browse"}); err != nil {
		t.Fatal(err)
	}
	alert.ID = alerts.NewID()
	post("acl_denied")
	if _, err := receiver.SetPeerAccess(ctx, senderID.ID, []string{"share:text"}); err != nil {
		t.Fatal(err)
	}
	off := false
	if err := alerts.SaveSettings(state, alerts.Settings{Receive: &off}); err != nil {
		t.Fatal(err)
	}
	post("alerts_off")
}

func TestLinkLeaseWatcherSleepsUntilTheDeadline(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	store, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	id, err := auth.Load(store, "lease")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(store, id, &filesproviders.Registry{})
	restored := make(chan struct{}, 1)
	srv.RestoreLink = func(context.Context) (protocol.ConnectionPrepareResult, error) {
		restored <- struct{}{}
		return protocol.ConnectionPrepareResult{OK: true}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.watchLinkLease(ctx)
	time.Sleep(50 * time.Millisecond) // the watcher is now idle, waiting up to a minute
	lease := fmt.Sprintf(`{"operation_id":"%s","peer_id":"peer","stage":"preparing","deadline_utc":%d}`,
		strings.Repeat("ab", 16), time.Now().Unix()+1)
	if _, err := store.DB.Exec("INSERT INTO preferences(key,value) VALUES('remote-link-lease-v1',?)", lease); err != nil {
		t.Fatal(err)
	}
	signalLeaseBegun()
	select {
	case <-restored:
	case <-time.After(4 * time.Second):
		t.Fatal("expired lease not restored after the begin signal")
	}
}
