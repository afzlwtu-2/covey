//go:build !slim || tailnet

// The Tailscale link: this computer's own Tailscale, or the node Covey runs itself (covey-tailnet), and the `tailnet` commands.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/links"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/tailnetipc"
	"covey/internal/transport"
	"covey/internal/transport/tailnet"
	"covey/internal/transport/tailscaled"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var tailnetOverlay = &overlay{link: "tailnet", addresses: systemTailnetAddress, listen: systemTailnetListener}

func init() {
	builtIn["tailnet"] = true
	linkParts["tailnet"] = linkPart{
		open: func(ctx context.Context, c linkCall) (transport.Provider, error) {
			mode := c.options["mode"]
			if mode == "" {
				mode = "auto"
			}
			p, err := openOverlay(ctx, c.state, c.options["socket"], mode, c.options["vpn"], c.options["vpn_ip"])
			if own, ok := p.(*tailnet.Provider); ok {
				own.PullNetwork = c.network
			} else if err == nil && c.network != nil {
				return nil, errors.New("download requires the app-private Tailscale network")
			}
			return p, err
		},
		status: func(ctx context.Context, c linkCall) links.Reply { return tailnetOverlay.status(ctx, c.state) },
	}
	agentServices["tailnet"] = agentService{
		start: func(e *agentEnv) func() {
			if !*e.flags.systemTailnet {
				return nil
			}
			return tailnetOverlay.run(e)
		},
	}
	addEarly(func(g *cliFlags, a []string) error { return tailnetProxyCommand(g, a) }, "tsnet-proxy")
	addEarly(func(g *cliFlags, a []string) error { return tailnetMatchCommand(g, a) }, "tsnet-match")
	addLocal(tailnetCommand, "tailnet")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return tailnetPairCommand(s, id, *g.state, *g.controlSocket, *g.tailnetMode, *g.endpoint, a)
	}, "tailnet-pair-match", "tailnet-pair")
}

// systemTailnetAddress is this computer's address in the Tailscale it runs itself.
func systemTailnetAddress(ctx context.Context) []netip.Addr {
	query, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop()
	status, err := (&tailscaled.Provider{}).Status(query)
	if err != nil || status.State != "Running" {
		return nil
	}
	for _, raw := range status.IPs {
		if ip, err := netip.ParseAddr(raw); err == nil && ip.Is4() {
			return []netip.Addr{ip}
		}
	}
	return nil
}

func systemTailnetListener(ctx context.Context, address string) (net.Listener, server.TailnetTagSource, error) {
	// Binding the destination address alone allows traffic from another interface.
	// Attach WhoIs authorization only when the kernel confines ingress to the TUN.
	config := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var optErr error
		if err := c.Control(func(fd uintptr) { optErr = unix.BindToDevice(int(fd), "tailscale0") }); err != nil {
			return err
		}
		return optErr
	}}
	listener, err := config.Listen(ctx, "tcp", address)
	if err != nil {
		listener, err = net.Listen("tcp", address)
		return listener, nil, err
	}
	return listener, func(ctx context.Context, conn net.Conn) []string {
		query, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return (&tailscaled.Provider{}).PeerTags(query, conn.RemoteAddr().String())
	}, nil
}

func openOverlay(ctx context.Context, stateDir, controlSocket, tailnetMode, vpn, vpnIP string) (transport.Provider, error) {
	socket := controlSocket
	if socket == "" {
		socket = filepath.Join(stateDir, "tailnet", "control.sock")
	}
	if runtime.GOOS != "android" && tailnetMode != "app" {
		sys := &tailscaled.Provider{}
		st, e := sys.Status(ctx)
		if e == nil && st.State == "Running" {
			return sys, nil
		} else if tailnetMode == "system" {
			return nil, errors.New("system Tailscale unavailable")
		}
	}
	app := &tailnet.Provider{Control: tailnetipc.Client{Socket: socket}}
	if runtime.GOOS == "android" && tailnetMode == "auto" {
		app.SystemVPN = tailnet.NewAndroidVPN(vpn, vpnIP)
	}
	return app, nil
}

// tailnetProxyCommand: tsnet-proxy HOST [PORT] connects stdin and stdout to a tailnet address.
func tailnetProxyCommand(g *cliFlags, a []string) error {
	if len(a) < 2 || len(a) > 3 {
		return errors.New("tsnet-proxy HOST [PORT]")
	}
	targetHost := a[1]
	targetPort := "22"
	targetAddr := a[1]
	if len(a) == 3 {
		targetPort = a[2]
		targetAddr = net.JoinHostPort(a[1], a[2])
	} else if h, p, spErr := net.SplitHostPort(a[1]); spErr == nil {
		targetHost = h
		targetPort = p
	}
	socket := *g.controlSocket
	if socket == "" {
		socket = filepath.Join(*g.state, "tailnet", "control.sock")
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var conn net.Conn
	var err error
	if runtime.GOOS != "android" && *g.tailnetMode != "app" {
		if _, statErr := os.Stat(socket); os.IsNotExist(statErr) {
			qCtx, qCancel := context.WithTimeout(sigCtx, 4*time.Second)
			st, stErr := (&tailscaled.Provider{}).Status(qCtx)
			qCancel()
			if stErr == nil {
				if resolvedIP := tailnetResolveIP(st, targetHost); resolvedIP != "" {
					conn, err = (&gwsocket.Dialer{Timeout: 8 * time.Second}).DialContext(sigCtx, "tcp", net.JoinHostPort(resolvedIP, targetPort))
				}
			}
		}
	}
	if conn == nil && err == nil {
		_, conn, err = (tailnetipc.Client{Socket: socket}).Exchange(sigCtx, tailnetipc.Request{
			Operation:    "stream",
			Target:       targetAddr,
			Purpose:      "termux",
			LegacyStream: true,
		})
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		close(done)
	}()
	_, _ = io.Copy(os.Stdout, conn)
	_ = conn.Close()
	<-done
	return nil
}

// tailnetMatchCommand: tsnet-match HOST succeeds when the tailnet has that device.
func tailnetMatchCommand(g *cliFlags, a []string) error {
	if len(a) != 2 {
		return errors.New("tsnet-match HOST")
	}
	socket := *g.controlSocket
	if socket == "" {
		socket = filepath.Join(*g.state, "tailnet", "control.sock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if runtime.GOOS != "android" && *g.tailnetMode != "app" {
		if _, statErr := os.Stat(socket); os.IsNotExist(statErr) {
			if st, stErr := (&tailscaled.Provider{}).Status(ctx); stErr == nil && tailnetHostMatches(st, a[1]) {
				return nil
			}
		}
	}
	st, _, err := (tailnetipc.Client{Socket: socket}).Exchange(ctx, tailnetipc.Request{
		Operation: "status",
	})
	if err == nil && tailnetHostMatches(st, a[1]) {
		return nil
	}
	os.Exit(1)
	return nil
}

func tailnetCommand(g *cliFlags, _ *storage.Store, _ *auth.Identity, a []string) error {
	if len(a) < 2 || len(a) > 3 {
		return errors.New("tailnet status|login|logout|probe|stop [TAILNET_IP]")
	}
	if runtime.GOOS != "android" && *g.tailnetMode != "app" {
		sys := &tailscaled.Provider{}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		st, e := sys.Status(ctx)
		cancel()
		if e == nil {
			if a[1] != "status" {
				return errors.New("existing system Tailscale is managed externally; Covey only reads/probes it")
			}
			return output(st)
		}
		if *g.tailnetMode == "system" {
			return e
		}
	}
	socket := *g.controlSocket
	if socket == "" {
		socket = filepath.Join(*g.state, "tailnet", "control.sock")
	}
	target := ""
	if len(a) == 3 {
		target = a[2]
	}
	v, _, err := (tailnetipc.Client{Socket: socket}).Exchange(context.Background(), tailnetipc.Request{Operation: a[1], Target: target})
	if err != nil {
		return err
	}
	if a[1] == "status" {
		v.Mode = "app"
	}
	return output(v)
}

func tailnetResolveIP(st tailnetipc.Response, target string) string {
	want := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(target), "."))
	if want == "" {
		return ""
	}
	pickIP := func(ips []string) string {
		for _, ip := range ips {
			if parsed := net.ParseIP(strings.TrimSpace(ip)); parsed != nil && parsed.To4() != nil {
				return parsed.String()
			}
		}
		if len(ips) > 0 {
			return strings.TrimSpace(ips[0])
		}
		return ""
	}
	if st.Hostname != "" && strings.EqualFold(strings.TrimSpace(st.Hostname), want) {
		if ip := pickIP(st.IPs); ip != "" {
			return ip
		}
	}
	for _, selfIP := range st.IPs {
		if strings.EqualFold(strings.TrimSpace(selfIP), want) {
			return strings.TrimSpace(selfIP)
		}
	}
	for _, peer := range st.Peers {
		if strings.EqualFold(strings.TrimSpace(peer.Name), want) {
			return pickIP(peer.IPs)
		}
		dnsFull := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(peer.DNSName), "."))
		if dnsFull != "" {
			dnsShort := strings.Split(dnsFull, ".")[0]
			if want == dnsFull || want == dnsShort {
				return pickIP(peer.IPs)
			}
		}
		for _, ip := range peer.IPs {
			if strings.EqualFold(strings.TrimSpace(ip), want) {
				return strings.TrimSpace(ip)
			}
		}
	}
	return ""
}

func tailnetHostMatches(st tailnetipc.Response, target string) bool {
	return tailnetResolveIP(st, target) != ""
}
