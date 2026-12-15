// Forwards one Android app's VPN traffic through Covey's process rules and protected sockets.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	netprocess "covey/internal/netgw/process"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/netstats"
	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const vpnMTU = 1500

func androidGatewayVPN(state, socket string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tun, lifetime, err := vpnTun(socket)
	if err != nil {
		return err
	}
	defer tun.Close()
	defer lifetime.Close()
	go func() {
		_, _ = io.Copy(io.Discard, lifetime)
		stop()
	}()
	dialer := &gwsocket.Dialer{Timeout: 10 * time.Second, Control: func(_, _ string, raw syscall.RawConn) error {
		var protectErr error
		if err := raw.Control(func(fd uintptr) { protectErr = vpnProtect(socket, int(fd)) }); err != nil {
			return err
		}
		return protectErr
	}}
	return forwardVPN(ctx, state, tun, dialer.DialContext)
}

func vpnControl(socket string) (*net.UnixConn, error) {
	var d gwsocket.Dialer
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	u := c.(*net.UnixConn)
	_ = u.SetDeadline(time.Now().Add(2 * time.Second))
	return u, nil
}

func vpnTun(socket string) (*os.File, net.Conn, error) {
	c, err := vpnControl(socket)
	if err != nil {
		return nil, nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = c.Close()
		}
	}()
	if _, err := c.Write([]byte{'T'}); err != nil {
		return nil, nil, err
	}
	b, control := make([]byte, 1), make([]byte, unix.CmsgSpace(4))
	n, size, _, _, err := c.ReadMsgUnix(b, control)
	if err != nil {
		return nil, nil, err
	}
	messages, err := unix.ParseSocketControlMessage(control[:size])
	if err != nil {
		return nil, nil, err
	}
	var fds []int
	for _, message := range messages {
		if rights, err := unix.ParseUnixRights(&message); err == nil {
			fds = append(fds, rights...)
		}
	}
	if n != 1 || b[0] != 'Y' || len(fds) != 1 {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		return nil, nil, errors.New("the Android VPN did not supply its TUN interface")
	}
	fd := fds[0]
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, nil, err
	}
	_ = c.SetDeadline(time.Time{})
	keep = true
	return os.NewFile(uintptr(fd), "covey-tun"), c, nil
}

func vpnProtect(socket string, fd int) error {
	c, err := vpnControl(socket)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, _, err := c.WriteMsgUnix([]byte{'P'}, unix.UnixRights(fd), nil); err != nil {
		return err
	}
	reply := make([]byte, 1)
	if _, err := io.ReadFull(c, reply); err != nil {
		return err
	}
	if reply[0] != 'Y' {
		return errors.New("Android couldn't exempt the gateway socket from the VPN")
	}
	return nil
}

type vpnStats struct {
	up, down, blocked atomic.Int64
	lastError         atomic.Pointer[string]
	flows             *netprocess.FlowTracker
}

func vpnDestination(id stack.TransportEndpointID) string {
	return net.JoinHostPort(id.LocalAddress.String(), strconv.Itoa(int(id.LocalPort)))
}

func forwardVPN(parent context.Context, state string, tun io.ReadWriteCloser, open func(context.Context, string, string) (net.Conn, error)) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer tun.Close()
	stop := context.AfterFunc(ctx, func() { _ = tun.Close() })
	defer stop()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	defer s.Close()
	link := channel.New(256, vpnMTU, "")
	if err := s.CreateNIC(1, link); err != nil {
		return fmt.Errorf("create VPN interface: %v", err)
	}
	if err := s.SetPromiscuousMode(1, true); err != nil {
		return fmt.Errorf("accept VPN destinations: %v", err)
	}
	if err := s.SetSpoofing(1, true); err != nil {
		return fmt.Errorf("route VPN replies: %v", err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}, {Destination: header.IPv6EmptySubnet, NIC: 1}})
	stats := &vpnStats{flows: netprocess.NewFlowTracker("vpn")}
	go stats.publish(ctx, state)
	dial := func(network, target string) (net.Conn, error) {
		conn, err := netprocess.DialProcess(ctx, state, network, target, open)
		if errors.Is(err, netprocess.ErrBlocked) {
			stats.blocked.Add(1)
		} else if err != nil {
			message := err.Error()
			stats.lastError.Store(&message)
		}
		return netstats.Unwrap(conn), err
	}

	tcpSlots := make(chan struct{}, 256)
	tcpForward := tcp.NewForwarder(s, 0, 128, func(r *tcp.ForwarderRequest) {
		select {
		case tcpSlots <- struct{}{}:
		default:
			r.Complete(true)
			return
		}
		defer func() { <-tcpSlots }()
		id := r.ID()
		target := vpnDestination(id)
		pid, proc := netprocess.LookupLocalPortOwner("tcp", id.RemotePort)
		upstream, err := dial("tcp", target)
		if err != nil {
			if errors.Is(err, netprocess.ErrBlocked) {
				stats.flows.Start("tcp", target, pid, proc, true)
			}
			r.Complete(true)
			return
		}
		defer upstream.Close()
		var queue waiter.Queue
		ep, createErr := r.CreateEndpoint(&queue)
		r.Complete(createErr != nil)
		if createErr != nil {
			return
		}
		flow := stats.flows.Start("tcp", target, pid, proc, false)
		defer flow.Close()
		bridgeVPN(ctx, gonet.NewTCPConn(&queue, ep), upstream, stats, flow, false)
	})
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpForward.HandlePacket)
	udpSlots := make(chan struct{}, 128)
	udpForward := udp.NewForwarder(s, func(r *udp.ForwarderRequest) {
		select {
		case udpSlots <- struct{}{}:
		default:
			return
		}
		var queue waiter.Queue
		ep, err := r.CreateEndpoint(&queue)
		if err != nil {
			<-udpSlots
			return
		}
		id := r.ID()
		target := vpnDestination(id)
		pid, proc := netprocess.LookupLocalPortOwner("udp", id.RemotePort)
		go func() {
			defer func() { <-udpSlots }()
			client := gonet.NewUDPConn(&queue, ep)
			defer client.Close()
			upstream, err := dial("udp", target)
			if err != nil {
				if errors.Is(err, netprocess.ErrBlocked) {
					stats.flows.Start("udp", target, pid, proc, true)
				}
				return
			}
			flow := stats.flows.Start("udp", target, pid, proc, false)
			defer flow.Close()
			bridgeVPN(ctx, client, upstream, stats, flow, true)
		}()
	})
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udpForward.HandlePacket)

	go func() {
		for {
			packet := link.ReadContext(ctx)
			if packet == nil {
				return
			}
			view := packet.ToView()
			packet.DecRef()
			_, err := tun.Write(view.AsSlice())
			view.Release()
			if err != nil {
				cancel()
				return
			}
		}
	}()
	packet := make([]byte, vpnMTU)
	for {
		n, err := tun.Read(packet)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if n == 0 {
			continue
		}
		var protocol tcpip.NetworkProtocolNumber
		switch header.IPVersion(packet[:n]) {
		case header.IPv4Version:
			protocol = ipv4.ProtocolNumber
		case header.IPv6Version:
			protocol = ipv6.ProtocolNumber
		default:
			continue
		}
		frame := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(packet[:n])})
		link.InjectInbound(protocol, frame)
		frame.DecRef()
	}
}

func bridgeVPN(ctx context.Context, client, upstream net.Conn, stats *vpnStats, flow *netprocess.TrackedFlow, packets bool) {
	defer client.Close()
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = upstream.Close()
	})
	defer stop()
	done := make(chan struct{}, 1)
	copyVPN := func(to, from net.Conn, bytes *atomic.Int64, isTx bool) {
		if packets {
			buffer := make([]byte, 65535)
			for {
				_ = from.SetReadDeadline(time.Now().Add(45 * time.Second))
				n, err := from.Read(buffer)
				if err != nil {
					break
				}
				written, err := to.Write(buffer[:n])
				if written > 0 {
					bytes.Add(int64(written))
					if isTx {
						flow.AddTx(int64(written))
					} else {
						flow.AddRx(int64(written))
					}
				}
				if err != nil {
					break
				}
			}
		} else {
			_, _ = io.Copy(netprocess.FlowWriter{Writer: to, Total: bytes, Flow: flow, IsTx: isTx}, from)
		}
		if half, ok := to.(interface{ CloseWrite() error }); ok && !packets {
			_ = half.CloseWrite()
		} else {
			_ = to.Close()
		}
	}
	go func() {
		copyVPN(upstream, client, &stats.up, true)
		done <- struct{}{}
	}()
	copyVPN(client, upstream, &stats.down, false)
	<-done
}

func (s *vpnStats) publish(ctx context.Context, state string) {
	path := filepath.Join(state, "network-vpn-status.json")
	defer os.Remove(path)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var last [4]int64
	var previousError *string
	first := true
	for {
		flows := s.flows.Snapshot()
		now := [4]int64{s.up.Load(), s.down.Load(), s.blocked.Load(), int64(len(flows))}
		lastError := s.lastError.Load()
		if first || now != last || previousError != lastError || len(flows) > 0 {
			first, last = false, now
			previousError = lastError
			if f, err := os.CreateTemp(state, ".network-vpn-*"); err == nil {
				err = json.NewEncoder(f).Encode(map[string]any{
					"sent_bytes": now[0], "received_bytes": now[1], "blocked_connections": now[2], "pid": int64(os.Getpid()),
					"last_error": lastError,
					"flows":      flows,
				})
				if closeErr := f.Close(); err == nil {
					err = closeErr
				}
				if err == nil {
					err = os.Rename(f.Name(), path)
				}
				if err != nil {
					_ = os.Remove(f.Name())
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
