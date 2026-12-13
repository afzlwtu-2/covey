// Package direct implements only explicitly selected on-link TCP networks.
package direct

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/netstats"
	"covey/internal/platform"
	"covey/internal/transport"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"time"
)

type Provider struct {
	Interface string
	Prefix    netip.Prefix
	Address   netip.Addr
	Discovery func(context.Context) ([]transport.Candidate, error)
}

// NewCIDR serves the LAN the app selected. It also
// works on Android versions that prohibit Go's netlink interface enumeration.
func NewCIDR(iface, cidr string) (*Provider, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() {
		return nil, errors.New("an explicit IPv4 LAN interface/address CIDR is required")
	}
	if iface == "" || p.Bits() < 8 || (!p.Addr().IsPrivate() && !p.Addr().IsLoopback()) {
		return nil, errors.New("only private LAN or loopback networks are supported")
	}
	return &Provider{Interface: iface, Prefix: p.Masked(), Address: p.Addr()}, nil
}
func (p *Provider) ID() string { return "direct-lan-v1" }
func (p *Provider) Capabilities() transport.Capabilities {
	return transport.Capabilities{Version: 1, Streams: true, Discovery: true}
}
func (p *Provider) NetworkCost(transport.Candidate) transport.NetworkCost {
	return transport.NetworkCost{Known: true}
}
func (p *Provider) DiscoverCandidates(ctx context.Context) ([]transport.Candidate, error) {
	if p.Discovery == nil {
		return nil, errors.New("discovery not configured")
	}
	return p.Discovery(ctx)
}
func (p *Provider) Check(endpoint string) error {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(host)
	if err != nil || !p.Prefix.Contains(a) {
		return errors.New("endpoint is not on this LAN")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("invalid endpoint port")
	}
	return nil
}
func (p *Provider) Dial(ctx context.Context, c transport.Candidate) (net.Conn, error) {
	if err := p.Check(c.Endpoint); err != nil {
		return nil, err
	}
	if c.Cost.Internet || c.Cost.Relayed {
		return nil, errors.New("route policy denies bulk connection")
	}
	d := gwsocket.Dialer{Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(p.Address.String())}, Control: platform.SocketControl,
		// A link that vanished (Wi-Fi to a hotspot, the peer left) fails in about 30 s instead
		// of Go's default 2.5 minutes, so terminals, chats and transfers reconnect; a healthy
		// idle link sends no more probes than before.
		KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 3}}
	conn, err := d.DialContext(ctx, "tcp4", c.Endpoint)
	if err != nil {
		return nil, err
	}
	return netstats.Wrap(conn, netstats.Key{Transport: netstats.TransportLAN}), nil
}
func (p *Provider) Listen(ctx context.Context, endpoint string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil {
		return nil, err
	}
	if host != p.Address.String() {
		return nil, errors.New("listener must bind the local LAN address")
	}
	lc := net.ListenConfig{Control: platform.SocketControl}
	return lc.Listen(ctx, "tcp4", endpoint)
}
func (p *Provider) Probe(ctx context.Context, c transport.Candidate) (transport.Candidate, error) {
	start := time.Now()
	conn, err := p.Dial(ctx, c)
	if err != nil {
		return c, err
	}
	conn.Close()
	c.RTT = time.Since(start)
	return c, nil
}
func (p *Provider) Close() error { return nil }
