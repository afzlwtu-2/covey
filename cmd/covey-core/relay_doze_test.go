package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"covey/internal/client"
	"covey/internal/filesproviders"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/relay"
	"covey/protocol"
)

// A phone in wake-on-demand mode drops its relay connections when idle; a dial from the
// owner makes the relay call the push gateway, the push touches the phone's wake marker
// (what the Android app does), and the request is served.
func TestAgentDozesUntilAPushWakesIt(t *testing.T) {
	dozeIdleOverride = time.Second
	defer func() { dozeIdleOverride = 0 }()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	os_, owner, _ := openTestDevice(t, "owner")
	ps, phone, phoneDir := openTestDevice(t, "phone")
	for _, r := range []struct {
		s  *storage.Store
		id string
	}{{os_, phone.ID}, {ps, owner.ID}} {
		if _, err := r.s.DB.Exec("INSERT INTO peers(id,name,status,expires) VALUES(?,?,?,0)", r.id, "fixture", "paired"); err != nil {
			t.Fatal(err)
		}
	}
	const token = "fcm-token_0123456789:abcdefghij"
	var wakes atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Token != token {
			w.WriteHeader(400)
			return
		}
		wakes.Add(1)
		touchAgentWake(phoneDir, agentWakePush)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer gateway.Close()
	clientFile := filepath.Join(t.TempDir(), "client.json")
	_ = os.WriteFile(clientFile, []byte(`{"project_id":"p","sender_id":"1","app_id":"1:1:android:x","api_key":"k"}`), 0o600)
	ep := startTestRelay(t, owner.ID, "--push-gateway", strings.TrimPrefix(gateway.URL, "http://"), "--push-client", clientFile)

	if _, err := os_.SaveRelaySettings(ctx, storage.RelaySettings{Enabled: true, Fleet: owner.ID,
		Relays: []storage.RelayEndpoint{ep}, Peers: map[string]string{phone.ID: "trusted"}}); err != nil {
		t.Fatal(err)
	}
	if res, err := pushRelayPolicy(ctx, os_, owner); err != nil {
		t.Fatalf("push policy: %v %v", err, res)
	}
	if _, err := ps.SaveRelaySettings(ctx, storage.RelaySettings{Enabled: true, Fleet: owner.ID,
		Relays: []storage.RelayEndpoint{ep}, Doze: true}); err != nil {
		t.Fatal(err)
	}
	if err := writePushToken(phoneDir, token); err != nil {
		t.Fatal(err)
	}
	newSrv := func() *server.Server {
		srv := server.New(ps, phone, &filesproviders.Registry{})
		srv.StateDir = phoneDir
		return srv
	}
	go runRelayListenerEvery(ctx, phoneDir, ps, phone, serveAs(newSrv), 200*time.Millisecond)
	status := func() map[string]any {
		var st map[string]any
		raw, _ := os.ReadFile(filepath.Join(phoneDir, relayStatusFile))
		_ = json.Unmarshal(raw, &st)
		return st
	}
	waitFor(t, "phone learns the push options and dozes", 15*time.Second, func() bool {
		st := status()
		return st["push"] != nil && st["dozing"] == true && st["listening"] == false
	})

	rp, ok := relayProvider(os_, owner)
	if !ok {
		t.Fatal("owner relay provider")
	}
	start := time.Now()
	rc := client.New(owner, os_, rp, transport.Candidate{DeviceID: phone.ID, Endpoint: relay.EndpointHost, Transport: relay.ID})
	var device protocol.Device
	err := rc.JSON(ctx, "/v1/device", nil, &device)
	rc.Close()
	if err != nil || device.ID != phone.ID {
		t.Fatalf("request to a dozing phone: %v (%s)", err, device.ID)
	}
	t.Logf("dozing phone answered in %v", time.Since(start).Round(time.Millisecond))
	if wakes.Load() != 1 {
		t.Fatalf("gateway called %d times", wakes.Load())
	}
	// Once the stream is closed and the idle time passes, it dozes again.
	waitFor(t, "phone dozes again", 15*time.Second, func() bool { return status()["dozing"] == true })

	// Without wake on demand it stays connected.
	if _, err := ps.SaveRelaySettings(ctx, storage.RelaySettings{Enabled: true, Fleet: owner.ID,
		Relays: []storage.RelayEndpoint{ep}}); err != nil {
		t.Fatal(err)
	}
	touchAgentWake(phoneDir, agentWakeRelay)
	waitFor(t, "phone stays online", 10*time.Second, func() bool {
		st := status()
		return st["dozing"] == false && st["listening"] == true
	})
	time.Sleep(2 * time.Second)
	if st := status(); st["dozing"] != false || st["listening"] != true {
		t.Fatalf("dozed without wake on demand: %v", st)
	}
}

// An Agent SSH or desktop session over tsnet, WireGuard or the LAN keeps the device awake, and
// the idle time counts from when it closes.
func TestLiveSessionsKeepTheDeviceAwake(t *testing.T) {
	a := newActivity()
	idle := time.Minute
	release := server.HoldSession()
	if until := a.busyUntil(idle); time.Until(until) < idle-time.Second {
		release()
		t.Fatalf("open session: busy until %v, want about a minute from now", until)
	}
	release()
	ended := server.LastSessionEnded()
	if until := a.busyUntil(idle); !until.Equal(ended.Add(idle)) {
		t.Fatalf("closed session: busy until %v, want %v", until, ended.Add(idle))
	}
}

// A direct LAN connection keeps the device awake like a relayed one and wakes a dozing loop.
func TestLANConnectionsCountAsActivity(t *testing.T) {
	a := newActivity()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tracked := a.track(ln)
	dialed := make(chan net.Conn, 1)
	go func() {
		c, _ := net.Dial("tcp", ln.Addr().String())
		dialed <- c
	}()
	conn, err := tracked.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if c := <-dialed; c != nil {
		defer c.Close()
	}
	select {
	case <-a.kick:
	default:
		t.Fatal("an accepted connection did not wake the relay loop")
	}
	idle := time.Minute
	if until := a.busyUntil(idle); time.Until(until) < idle-time.Second {
		t.Fatalf("open connection: busy until %v", until)
	}
	_ = conn.Close()
	_ = conn.Close() // closing twice counts once
	if n := a.open.Load(); n != 0 {
		t.Fatalf("open connections = %d after close", n)
	}
}

func TestActivityWakeHoldsByFeaturePath(t *testing.T) {
	cases := []struct {
		path string
		want time.Duration
	}{
		{"/v1/device", 0},
		{"/v1/files/list", fileManagerWakeHold},
		{"/v1/files/stat", fileManagerWakeHold},
		{"/v1/termux-files/roots", fileManagerWakeHold},
		{"/v1/files/range", mediaStreamWakeHold},
		{"/v1/ssh", terminalWakeHold},
		{"/v1/terminal-files/list", terminalWakeHold},
		{"/v1/chat", agentChatWakeHold},
		{"/v1/chat/sessions/c1/events", agentChatWakeHold},
	}
	for _, tc := range cases {
		if got := holdDurationForPath(tc.path); got != tc.want {
			t.Errorf("holdDurationForPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	// Passive /v1/device does not set a feature wake hold.
	a := newActivity()
	a.noteActivity("/v1/device")
	if a.busyNow() {
		t.Fatal("passive /v1/device check should not hold busyNow true")
	}

	// Active media range request holds device awake for mediaStreamWakeHold (> defaultDozeIdle).
	a.noteActivity("/v1/files/range")
	if !a.busyNow() {
		t.Fatal("expected busyNow true during media stream wake hold")
	}
	if until := a.busyUntil(defaultDozeIdle); time.Until(until) < mediaStreamWakeHold-2*time.Second {
		t.Fatalf("busyUntil after /v1/files/range = %v, want >= ~%v", time.Until(until), mediaStreamWakeHold)
	}
	select {
	case <-a.kick:
	default:
		t.Fatal("expected noteActivity with wake hold to kick relay loop")
	}
}

// The relay loop calls busyNow when kicked. A working chat must not make busyNow kick again,
// or the loop spins at full CPU for as long as the chat works.
func TestWorkingChatDoesNotKickRelayLoopFromBusyNow(t *testing.T) {
	a := newActivity()
	a.setBusyCheck(func() bool { return true })
	for range 3 {
		if !a.busyNow() {
			t.Fatal("a working chat should keep the device busy")
		}
		_ = a.busyUntil(defaultDozeIdle)
	}
	select {
	case <-a.kick:
		t.Fatal("busyNow kicked the relay loop: the loop would spin")
	default:
	}
	if time.Until(time.Unix(0, a.holdUntil.Load())) < agentChatWakeHold-2*time.Second {
		t.Fatal("a working chat should keep the trailing post-turn hold fresh")
	}
	// A real change in local busy work still wakes the loop.
	a.extendHold(time.Hour)
	select {
	case <-a.kick:
	default:
		t.Fatal("extending the hold should wake the relay loop")
	}
}

// serveAs answers a link's connections like the agent does, with the server newSrv makes.
func serveAs(newSrv func() *server.Server) func(context.Context, net.Listener) {
	return func(ctx context.Context, ln net.Listener) { _ = newSrv().Serve(ctx, agentActivity.track(ln)) }
}
