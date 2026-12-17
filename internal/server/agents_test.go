// Tests the Agents tab routes: the terminal grant, subscribe/pause/off, hook installation and alerts accepted only from subscribed devices.
package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/netstats"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
)

func TestAgentsTabSubscription(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	open := func(name string) (*storage.Store, *auth.Identity) {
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
	laptop, laptopID := open("laptop")
	phone, phoneID := open("phone")
	if err := phone.TrustOutbound(laptopID.ID, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.TrustOutbound(phoneID.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptopState := filepath.Join(root, "laptop")
	phoneState := filepath.Join(root, "phone")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	serve := func(store *storage.Store, id *auth.Identity, w *AgentWatch, state string) string {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		srv := New(store, id, &filesproviders.Registry{})
		srv.Agents = w
		srv.Alerts = func(_ context.Context, a alerts.Alert) (bool, error) { return alerts.Receive(state, a) }
		go func() { _ = srv.Serve(ctx, listener) }()
		return listener.Addr().String()
	}
	laptopAddr := serve(laptop, laptopID, &AgentWatch{State: laptopState}, laptopState)
	phoneAddr := serve(phone, phoneID, &AgentWatch{State: phoneState}, phoneState)
	provider, err := direct.NewCIDR("lo", "127.0.0.1/8")
	if err != nil {
		t.Fatal(err)
	}
	toLaptop := client.New(phoneID, phone, provider, transport.Candidate{DeviceID: laptopID.ID, Endpoint: laptopAddr})
	defer toLaptop.Close()
	toPhone := client.New(laptopID, laptop, provider, transport.Candidate{DeviceID: phoneID.ID, Endpoint: phoneAddr})
	defer toPhone.Close()
	expect := func(err error, code string) {
		t.Helper()
		if code == "" && err != nil {
			t.Fatal(err)
		}
		if code != "" && (err == nil || !strings.Contains(err.Error(), code)) {
			t.Fatalf("wanted %s, got %v", code, err)
		}
	}

	// Without "Terminal and commands" the phone can neither subscribe nor read agents, and the
	// owner sees its request.
	var res map[string]any
	expect(toLaptop.PostJSON(ctx, agentwatch.SubscriptionPath, map[string]string{"state": "on"}, &res), "ssh_approval_required")
	expect(toLaptop.JSON(ctx, agentwatch.ListPath, nil, &res), "ssh_approval_required")
	if access, _ := laptop.AgentSSHAccess(ctx, phoneID.ID, ""); !access.Requested {
		t.Fatal("refused subscription not shown to the owner as a request")
	}
	if len(agentwatch.Subscribers(laptopState)) != 0 {
		t.Fatal("subscribed without the grant")
	}
	if _, err := laptop.SetAgentSSHAccess(ctx, phoneID.ID, true); err != nil {
		t.Fatal(err)
	}
	expect(toLaptop.PostJSON(ctx, agentwatch.SubscriptionPath, map[string]string{"state": "always"}, &res), "invalid_subscription")
	expect(toLaptop.PostJSON(ctx, agentwatch.SubscriptionPath, map[string]string{"state": "on"}, &res), "")
	if res["subscription"] != "on" || res["hooks"] != nil {
		t.Fatalf("%v", res)
	}
	// Terminal agent hooks are no longer installed.
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hooks installed: %v", err)
	}
	if got := agentwatch.ActiveSubscribers(laptopState); len(got) != 1 || got[0] != phoneID.ID {
		t.Fatalf("%v", got)
	}
	expect(toLaptop.JSON(ctx, agentwatch.ListPath, nil, &res), "")
	if res["subscription"] != "on" || len(res["agents"].([]any)) != 0 {
		t.Fatalf("%v", res)
	}
	expect(toLaptop.PostJSON(ctx, agentwatch.AnswerPath, agentwatch.Answer{Agent: "t0000000000-3", Option: "1"}, &res), "agent_gone")

	// The phone takes alerts only from devices it subscribed to, without the text grant.
	if _, err := phone.SetPeerAccess(ctx, laptopID.ID, []string{"files:browse"}); err != nil {
		t.Fatal(err)
	}
	alert := alerts.Alert{ID: alerts.NewID(), Title: "Claude needs your approval", Kind: "approval",
		Agent: "t0000000000-3", Options: []alerts.Option{{Key: "1", Label: "Yes"}, {Key: "2", Label: "No"}}}
	var reply map[string]string
	expect(toPhone.PostJSON(ctx, alerts.Path, alert, &reply), "not_subscribed")
	// A device that started agent chats on the laptop gets those chats' alerts unasked, and
	// nothing else from it.
	if err := agentwatch.NoteStarted(phoneState, laptopID.ID); err != nil {
		t.Fatal(err)
	}
	expect(toPhone.PostJSON(ctx, alerts.Path, alert, &reply), "not_subscribed")
	chatAlert := alerts.Alert{ID: alerts.NewID(), Title: "Claude Code: fix it", Body: "Finished", Kind: "done", Source: "chat", Chat: "c1"}
	expect(toPhone.PostJSON(ctx, alerts.Path, chatAlert, &reply), "")
	if h := alerts.History(phoneState); len(h) != 1 || h[0].Chat != "c1" {
		t.Fatalf("%+v", h)
	}
	if err := alerts.Dismiss(phoneState, chatAlert.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agentwatch.SetFollowing(phoneState, laptopID.ID, "laptop", agentwatch.On); err != nil {
		t.Fatal(err)
	}
	expect(toPhone.PostJSON(ctx, alerts.Path, alert, &reply), "")
	if h := alerts.History(phoneState); len(h) != 1 || h[0].Agent != alert.Agent || len(h[0].Options) != 2 {
		t.Fatalf("%+v", h)
	}
	if _, err := agentwatch.SetFollowing(phoneState, laptopID.ID, "laptop", agentwatch.Paused); err != nil {
		t.Fatal(err)
	}
	alert.ID = alerts.NewID()
	expect(toPhone.PostJSON(ctx, alerts.Path, alert, &reply), "alerts_paused")

	// Pausing keeps the subscription; leaving needs no grant.
	expect(toLaptop.PostJSON(ctx, agentwatch.SubscriptionPath, map[string]string{"state": "paused"}, &res), "")
	if len(agentwatch.ActiveSubscribers(laptopState)) != 0 || agentwatch.Subscribers(laptopState)[phoneID.ID].State != "paused" {
		t.Fatal("pause not recorded")
	}
	if _, err := laptop.SetAgentSSHAccess(ctx, phoneID.ID, false); err != nil {
		t.Fatal(err)
	}
	expect(toLaptop.PostJSON(ctx, agentwatch.SubscriptionPath, map[string]string{"state": "on"}, &res), "ssh_approval_required")
	expect(toLaptop.PostJSON(ctx, agentwatch.SubscriptionPath, map[string]string{"state": "off"}, &res), "")
	if len(agentwatch.Subscribers(laptopState)) != 0 {
		t.Fatal("still subscribed")
	}
}

func TestAgentsCacheTheCallersOwnEndpointOnly(t *testing.T) {
	t.Parallel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.TrustOutbound("peer", "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	srv := New(store, nil, &filesproviders.Registry{})
	for _, c := range []struct{ remote, header string }{
		{"192.168.1.20:51000", "192.168.1.20:40001"}, // its own address: kept
		{"192.168.1.20:51000", "10.0.0.9:22"},        // someone else's: ignored
		{"127.0.0.1:51000", "192.168.1.20:0"},        // relay or no port: ignored
	} {
		r, _ := http.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote
		r.Header.Set(EndpointHeader, c.header)
		srv.noteCallerEndpoint(r, "peer")
	}
	recs, err := store.EndpointRecords("peer")
	if err != nil || len(recs) != 1 || recs[0].Endpoint != "192.168.1.20:40001" {
		t.Fatalf("%+v %v", recs, err)
	}
}

func TestNoteInboundContactRecordsTailnetEndpoint(t *testing.T) {
	t.Parallel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	peerStore, err := storage.Open(filepath.Join(t.TempDir(), "peer"))
	if err != nil {
		t.Fatal(err)
	}
	defer peerStore.Close()
	peerIDObj, err := auth.Load(peerStore, "phone")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.TrustOutbound(peerIDObj.ID, "phone", "paired"); err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(peerIDObj.Certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	srv := New(store, nil, &filesproviders.Registry{})
	r, _ := http.NewRequest(http.MethodGet, "/v1/device", nil)
	r.RemoteAddr = "100.100.78.84:54321"
	r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}
	meter := netstats.NewMeter(netstats.Key{Transport: netstats.TransportTailnet})
	r = r.WithContext(context.WithValue(r.Context(), meterKey{}, meter))

	srv.noteInboundContact(r)

	conn, err := store.Connection(peerIDObj.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if conn.TailnetEndpoint != "100.100.78.84:8731" {
		t.Fatalf("expected learned tailnet endpoint 100.100.78.84:8731, got %q", conn.TailnetEndpoint)
	}
	if ep := inboundTailnetEndpoint("127.0.0.1:54321"); ep != "" {
		t.Fatalf("loopback must not be recorded as tailnet: %q", ep)
	}
	if ep := inboundTailnetEndpoint("192.168.1.10:54321"); ep != "" {
		t.Fatalf("LAN address must not be recorded as tailnet: %q", ep)
	}
}
