// Exercises the app VPN forwarder with real TCP and UDP packets over an isolated in-memory TUN.
package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"covey/internal/netgw/process"
	gwsocket "covey/internal/netgw/socket"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

func TestGatewayForwarderRoutesTCPAndUDP(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state := t.TempDir()
	tun, client, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("198.18.0.1")}, nil, vpnMTU)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	outbound, gateway := net.Pipe()
	defer outbound.Close()
	go func() {
		b := [][]byte{make([]byte, vpnMTU)}
		n := []int{0}
		for {
			if _, err := tun.Read(b, n, 0); err != nil {
				return
			}
			if _, err := outbound.Write(b[0][:n[0]]); err != nil {
				return
			}
		}
	}()
	go func() {
		b := make([]byte, vpnMTU)
		for {
			n, err := outbound.Read(b)
			if err != nil {
				return
			}
			if _, err := tun.Write([][]byte{b[:n]}, 0); err != nil {
				return
			}
		}
	}()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	packets, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer packets.Close()
	go func() {
		b := make([]byte, 1500)
		for {
			n, addr, err := packets.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = packets.WriteTo(b[:n], addr)
		}
	}()
	d := &gwsocket.Dialer{Timeout: time.Second}
	done := make(chan error, 1)
	go func() {
		done <- forwardVPN(ctx, state, gateway, func(ctx context.Context, network, _ string) (net.Conn, error) {
			target := listener.Addr()
			if network == "udp" {
				target = packets.LocalAddr()
			}
			return d.DialContext(ctx, network, target.String())
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	ip := netip.MustParseAddr("192.0.2.4")
	check := func(conn net.Conn, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 2)
		if _, err := io.ReadFull(conn, b); err != nil || string(b) != "ok" {
			t.Fatalf("echo: %q, %v", b, err)
		}
	}
	dialCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	check(client.DialContextTCPAddrPort(dialCtx, netip.AddrPortFrom(ip, 443)))
	check(client.DialUDPAddrPort(netip.AddrPort{}, netip.AddrPortFrom(ip, 53)))

	if err := process.SaveProcessPolicy(state, process.ProcessPolicy{Version: 1, Linux: "off", Android: "vpn", Deny: []string{"192.0.2.0/24"}}); err != nil {
		t.Fatal(err)
	}
	if conn, err := client.DialContextTCPAddrPort(dialCtx, netip.AddrPortFrom(ip, 80)); err == nil {
		conn.Close()
		t.Fatal("VPN reached the blocked network")
	}
}
