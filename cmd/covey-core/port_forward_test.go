// Tests `port-forward` end to end over Covey's in-process SSH server: a loopback web server on the "peer" opens through the local port, and the server refuses non-loopback targets.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"covey/internal/bootstrap"
	"covey/internal/sshserver"
)

func TestPortForwardServesThePeersLoopbackPort(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "dark gem preview")
	}))
	defer web.Close()
	port := web.Listener.Addr().(*net.TCPAddr).Port
	keys := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The SSH server side of each "stream": a real TCP pair (net.Pipe would deadlock the
	// version exchange, which both ends write at once).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = sshserver.HandleMTLSConn(ctx, c, keys, "peer-1") }()
		}
	}()
	dial := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	}

	stdinR, stdinW := io.Pipe()
	outR, outW := io.Pipe()
	errc := make(chan error, 1)
	go func() { errc <- portForwardCommand(ctx, dial, fmt.Sprint(port), stdinR, outW) }()
	var ready struct{ Port int }
	line, err := bufio.NewReader(outR).ReadString('\n')
	if err != nil || json.Unmarshal([]byte(line), &ready) != nil || ready.Port == 0 {
		t.Fatalf("ready line %q: %v", line, err)
	}
	res, err := (&http.Client{Timeout: 10 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/", ready.Port))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "dark gem preview" {
		t.Fatalf("body %q", body)
	}

	// Another host is not forwarded: the peer is not a proxy into its network.
	conn, _ := dial(ctx)
	c, err := bootstrap.NewAgentSSHClient(ctx, conn, "covey-agent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Dial("tcp", "192.0.2.1:80"); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("non-loopback forward: %v", err)
	}
	_ = c.Close()

	// The app went away: the command ends.
	_ = stdinW.Close()
	select {
	case err := <-errc:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("port-forward kept running after stdin closed")
	}
}
