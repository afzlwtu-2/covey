// Tests POST /v1/ring: pairing, the text permission, modes, and that the sender comes from mTLS.
package server

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/ring"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
)

func TestRingDelivery(t *testing.T) {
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
	srv := New(receiver, receiverID, &filesproviders.Registry{})
	srv.Ring = func(_ context.Context, e ring.Event) error {
		_, err := ring.Receive(state, e)
		return err
	}
	go func() { _ = srv.Serve(ctx, listener) }()
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	cl := client.New(senderID, sender, provider, transport.Candidate{DeviceID: receiverID.ID, Endpoint: listener.Addr().String()})
	defer cl.Close()
	post := func(body any, want string) map[string]string {
		t.Helper()
		var reply map[string]string
		err := cl.PostJSON(ctx, ring.Path, body, &reply)
		if want == "" && err != nil {
			t.Fatalf("ring failed: %v", err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("wanted %s, got %v", want, err)
		}
		return reply
	}
	post(ring.Request{Mode: ring.ModeRing}, "unpaired_device")
	if err := receiver.TrustOutbound(senderID.ID, "sender", "paired"); err != nil {
		t.Fatal(err)
	}
	// The sender cannot name itself: the event carries the mTLS identity.
	spoof := map[string]string{"mode": "vibrate", "message": "where are you?\x07", "from": "spoofed", "from_id": "spoofed"}
	if r := post(spoof, ""); r["status"] != "delivered" || r["mode"] != "vibrate" {
		t.Fatalf("%v", r)
	}
	post(ring.Request{Mode: "explode"}, "invalid_ring_mode")
	entries, err := os.ReadDir(ring.InboxDir(state))
	if err != nil || len(entries) != 1 {
		t.Fatalf("inbox: %v %v", entries, err)
	}
	raw, err := os.ReadFile(filepath.Join(ring.InboxDir(state), entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var e ring.Event
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	if e.FromID != senderID.ID || e.From != "sender" || e.Mode != "vibrate" || e.Message != "where are you?" {
		t.Fatalf("event: %+v", e)
	}
	if info, err := os.Stat(ring.InboxDir(state)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("inbox must be private: %v %v", info, err)
	}
	// A device whose explicit grant leaves out text cannot ring.
	if _, err := receiver.SetPeerAccess(ctx, senderID.ID, []string{"files:browse"}); err != nil {
		t.Fatal(err)
	}
	post(ring.Request{Mode: ring.ModeRing}, "ring_not_allowed")
	if _, err := receiver.SetPeerAccess(ctx, senderID.ID, []string{"share:text"}); err != nil {
		t.Fatal(err)
	}
	post(ring.Request{Mode: ring.ModeStop}, "")
	// Without a player (older agents), the route says so.
	srv.Ring = nil
	post(ring.Request{Mode: ring.ModeRing}, "ring_unavailable")
}

func TestRingRequestNormalize(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "ring", " Notify ": "notify", "VIBRATE": "vibrate", "stop": "stop"} {
		r, err := ring.Request{Mode: in, Message: "x"}.Normalize()
		if err != nil || r.Mode != want {
			t.Fatalf("%q: %v %v", in, r, err)
		}
		if want == "stop" && r.Message != "" {
			t.Fatal("stop carries no message")
		}
	}
	if _, err := (ring.Request{Mode: "loud"}).Normalize(); err == nil {
		t.Fatal("unknown mode accepted")
	}
	r, _ := ring.Request{Message: strings.Repeat("é", 400)}.Normalize()
	if len(r.Message) > ring.MaxMessage+len("…") {
		t.Fatalf("message not bounded: %d", len(r.Message))
	}
}
