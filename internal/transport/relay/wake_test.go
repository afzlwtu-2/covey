package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDialWakesADozingDeviceThroughThePushGateway runs the real relay with a fake push
// gateway: a device that registered a token and then dropped its connections (dozing) is
// woken by the first dial, which then connects through it.
func TestDialWakesADozingDeviceThroughThePushGateway(t *testing.T) {
	owner, phone, laptop := signer(t), signer(t), signer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	const token = "fcm-token_0123456789:abcdefghij"
	var (
		mu      sync.Mutex
		running *Listener
		relays  []Endpoint
	)
	var wakes atomic.Int32
	var answer atomic.Int32
	answer.Store(http.StatusOK)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Token string            `json:"token"`
			Data  map[string]string `json:"data"`
		}
		if r.URL.Path != "/v1/send" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Token != token || req.Data["w"] != "1" || req.Data["n"] == "" {
			t.Errorf("unexpected gateway request %s %+v", r.URL.Path, req)
			w.WriteHeader(400)
			return
		}
		wakes.Add(1)
		if code := int(answer.Load()); code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		// The phone receives the push and comes back online.
		mu.Lock()
		if running == nil {
			running = (&Client{Signer: phone, Fleet: owner.ID, Relays: relays, PushToken: token}).Listen(ctx)
			go echo(running)
		}
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer gateway.Close()

	clientFile := filepath.Join(t.TempDir(), "client.json")
	_ = os.WriteFile(clientFile, []byte(`{"project_id":"p","sender_id":"1","app_id":"1:1:android:x","api_key":"k"}`), 0o600)
	addr := freeAddr(t)
	state := t.TempDir()
	cmd := exec.Command(relayBinary(t), "--name", "dxb", "--fleet", owner.ID, "--listen", addr, "--state", state,
		"--push-gateway", strings.TrimPrefix(gateway.URL, "http://"), "--push-client", clientFile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	relays = []Endpoint{{Name: "dxb", URL: "ws://" + addr + Path}}
	for i := 0; i < 200; i++ {
		if c, err := (&Client{Signer: owner, Fleet: owner.ID, Relays: relays}).Probe(ctx, relays[0]); err == nil {
			c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ownerC := &Client{Signer: owner, Fleet: owner.ID, Relays: relays}
	doc, _ := BuildPolicy(owner.ID, map[string]string{phone.ID: ClassTrusted, laptop.ID: ClassTrusted}, 1)
	if errs := ownerC.PushPolicy(ctx, doc); errs["dxb"] != nil {
		t.Fatal(errs["dxb"])
	}

	// The phone connects once, learns the Firebase options and registers its token.
	l := (&Client{Signer: phone, Fleet: owner.ID, Relays: relays, PushToken: token}).Listen(ctx)
	waitOnline(t, ownerC, phone.ID)
	tokens := filepath.Join(state, "push-"+owner.ID+".json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(tokens)
		if strings.Contains(string(b), token) {
			if st, _ := os.Stat(tokens); st.Mode().Perm() != 0o600 {
				t.Fatalf("token file mode %v", st.Mode().Perm())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("relay never stored the push token")
		}
		time.Sleep(50 * time.Millisecond)
	}
	var cfg map[string]string
	if err := json.Unmarshal(l.PushConfig(), &cfg); err != nil || cfg["app_id"] != "1:1:android:x" {
		t.Fatalf("push config %s", l.PushConfig())
	}
	// Dozing: no connection to the relay at all.
	_ = l.Close()
	waitGone(t, ownerC, phone.ID)

	start := time.Now()
	c, err := ownerC.Dial(ctx, phone.ID)
	if err != nil {
		t.Fatalf("dial a dozing phone: %v", err)
	}
	roundTrip(t, c, 64<<10)
	_ = c.Close()
	if wakes.Load() != 1 {
		t.Fatalf("gateway called %d times", wakes.Load())
	}
	t.Logf("woken and connected in %v", time.Since(start).Round(time.Millisecond))

	// A token FCM no longer knows is forgotten: the next dial fails at once without a push.
	// (Another dialer, since one dialer gets one push per 30 s.)
	laptopC := &Client{Signer: laptop, Fleet: owner.ID, Relays: relays}
	mu.Lock()
	_ = running.Close()
	running = nil
	mu.Unlock()
	waitGone(t, ownerC, phone.ID)
	answer.Store(http.StatusGone)
	start = time.Now()
	if _, err := laptopC.Dial(ctx, phone.ID); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("dial with unregistered token: %v", err)
	}
	if _, err := laptopC.Dial(ctx, phone.ID); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("second dial: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("refusals took %v; they should not wait for a wake", time.Since(start))
	}
	if wakes.Load() != 2 {
		t.Fatalf("gateway called %d times; the forgotten token was used again", wakes.Load())
	}
	if b, _ := os.ReadFile(tokens); strings.Contains(string(b), token) {
		t.Fatal("unregistered token still saved")
	}
}

func waitGone(t *testing.T, c *Client, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		peers, _ := c.List(context.Background())
		found := false
		for _, p := range peers {
			found = found || p.ID == id
		}
		if !found {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s still online", id[:12])
}
