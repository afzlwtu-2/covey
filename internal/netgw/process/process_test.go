// Tests process destination rules, authenticated proxying and scope-specific firewall rules.
package process

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	gwsocket "covey/internal/netgw/socket"
)

func TestPolicyCanonicalAndScopeLimited(t *testing.T) {
	state := t.TempDir()
	p := ProcessPolicy{Version: 1, Linux: "filter", Android: "vpn",
		Deny: []string{"192.0.2.9/24", "2001:db8::2/64", "192.0.2.0/24"}}
	if err := SaveProcessPolicy(state, p); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProcessPolicy(state)
	if err != nil || len(got.Deny) != 2 || !got.Blocks(netip.MustParseAddr("192.0.2.12")) ||
		!got.Blocks(netip.MustParseAddr("2001:db8::123")) || got.Blocks(netip.MustParseAddr("127.0.0.1")) {
		t.Fatalf("policy: %+v %v", got, err)
	}
	uid := strconv.Itoa(os.Getuid())
	unit := "covey-net-0123456789abcdef0123.scope"
	prefix := "user.slice/user-" + uid + ".slice/user@" + uid + ".service/app.slice/"
	path, err := scopePath(unit, []byte("0::/"+prefix+unit+"\n"))
	if err != nil || path != prefix+unit {
		t.Fatalf("scope path: %q %v", path, err)
	}
	rules := nftScopeRules("covey_fixture", path, os.Getuid(), got.Deny)
	if strings.Count(rules, "socket cgroupv2 level 5") != 2 ||
		!strings.Contains(rules, "ip6 daddr 2001:db8::/64") || !strings.Contains(rules, "policy accept") {
		t.Fatalf("unexpected rules: %s", rules)
	}
	if _, err := scopePath(unit, []byte("0::/"+prefix+"different.scope\n")); err == nil {
		t.Fatal("accepted a different cgroup")
	}
}

func TestProxyRequiresCredentialsAndBlocksDestination(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state := t.TempDir()
	policy := ProcessPolicy{Version: 1, Linux: "off", Android: "off", Proxy: true}
	if err := SaveProcessPolicy(state, policy); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ServeProcessProxy(ctx, state) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var u *url.URL
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if endpoint := ProcessProxyAddress(state); endpoint != "" {
			var err error
			u, err = url.Parse(endpoint)
			if err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if u == nil {
		t.Fatal("proxy never became ready")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy authorization leaked to the destination")
		}
		_, _ = io.WriteString(w, "allowed")
	}))
	defer upstream.Close()
	try := func(proxy *url.URL, status int) {
		t.Helper()
		dialer := &gwsocket.Dialer{Timeout: time.Second}
		tr := &http.Transport{Proxy: http.ProxyURL(proxy), DialContext: dialer.DialContext}
		defer tr.CloseIdleConnections()
		response, err := (&http.Client{Transport: tr, Timeout: time.Second}).Get(upstream.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Errorf("response %d, expected %d", response.StatusCode, status)
		}
	}
	none := *u
	none.User = nil
	try(&none, http.StatusProxyAuthRequired)
	try(u, http.StatusOK)
	policy.Deny = []string{"127.0.0.1/32"}
	if err := SaveProcessPolicy(state, policy); err != nil {
		t.Fatal(err)
	}
	try(u, http.StatusBadGateway)
	_, err := DialProcess(ctx, state, "tcp", "127.0.0.1:80", func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("blocked address reached dial")
		return nil, nil
	})
	if !errors.Is(err, ErrBlocked) {
		t.Fatal(err)
	}
}

func TestFlowTrackerRecordsActiveAndRecentFlows(t *testing.T) {
	tr := NewFlowTracker("vpn")
	f := tr.Start("tcp", "140.82.121.4:443", 4321, "curl", false)
	f.AddTx(512)
	f.AddRx(2048)
	snap := tr.Snapshot()
	if len(snap) != 1 || snap[0].PID != 4321 || snap[0].Process != "curl" || snap[0].Rx != 2048 || snap[0].Tx != 512 || !snap[0].Active || snap[0].Source != "vpn" {
		t.Fatalf("unexpected active snapshot: %+v", snap)
	}
	f.Close()
	snap = tr.Snapshot()
	if len(snap) != 1 || snap[0].Active {
		t.Fatalf("closed flow should remain visible for recent window: %+v", snap)
	}
}
