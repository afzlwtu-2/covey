package tailnet

import (
	"context"
	"covey/internal/links"
	"covey/internal/netstats"
	"covey/internal/tailnetipc"
	"covey/internal/transport"
	"errors"
	"net"
	"time"
)

// Provider wraps app-only tsnet byte streams. It is never a LAN fallback.
type Provider struct {
	Control     tailnetipc.Client
	PullNetwork func() (string, error)
	SystemVPN   *AndroidVPN
}

func (*Provider) ID() string { return "tsnet-v1" }
func (*Provider) Capabilities() transport.Capabilities {
	return transport.Capabilities{Version: 1, Streams: true}
}
func (*Provider) DiscoverCandidates(context.Context) ([]transport.Candidate, error) {
	return nil, errors.New("select a tailnet endpoint and verify its Covey key")
}
func (p *Provider) Probe(ctx context.Context, c transport.Candidate) (transport.Candidate, error) {
	if p.SystemVPN.canReach(c.Endpoint) {
		c.PathKind = "unknown"
		c.Cost = p.NetworkCost(c)
		return c, nil
	}
	v, _, err := p.Control.Exchange(ctx, tailnetipc.Request{Operation: "probe", Target: c.Endpoint})
	if err != nil {
		return c, err
	}
	if v.Path == nil {
		return c, errors.New("path status unavailable")
	}
	c.Direct = v.Path.Kind == "direct"
	c.PathKind = v.Path.Kind
	c.Relay = v.Path.Relay
	c.Cost = transport.NetworkCost{Known: v.Path.Kind != "unknown", Internet: true, Relayed: v.Path.Kind == "derp" || v.Path.Kind == "peer-relay"}
	c.RTT = time.Duration(v.Path.RTTSeconds * float64(time.Second))
	c.Observed = v.Path.Observed
	return c, nil
}
func (p *Provider) Dial(ctx context.Context, c transport.Candidate) (net.Conn, error) {
	req := tailnetipc.Request{Operation: "stream", Target: c.Endpoint, LegacyStream: true}
	if p.PullNetwork != nil {
		handle, err := p.PullNetwork()
		if err != nil {
			return nil, err
		}
		req.NetworkHandle = handle
	}
	if p.SystemVPN.canReach(c.Endpoint) {
		if req.NetworkHandle != "" && req.NetworkHandle != p.SystemVPN.handle {
			return nil, &net.OpError{Op: "dial", Net: "tailscale", Err: links.ErrNetworkChanged}
		}
		conn, err := p.SystemVPN.dial(ctx, c.Endpoint)
		if err != nil {
			return nil, err
		}
		return netstats.Wrap(conn, netstats.Key{Transport: netstats.TransportTailnet}), nil
	}
	_, conn, err := p.Control.Exchange(ctx, req)
	if errors.Is(err, tailnetipc.ErrNetworkBinding) {
		err = &net.OpError{Op: "dial", Net: "tailscale", Err: links.ErrNetworkChanged}
	}
	if err != nil {
		return nil, err
	}
	// The stream runs inside the app's Tailscale node, which counts the wire bytes.
	return netstats.Wrap(conn, netstats.Key{Transport: netstats.TransportTailnet, Link: "tsnet", Inner: true}), nil
}
func (*Provider) Listen(context.Context, string) (net.Listener, error) {
	return nil, errors.New("the tsnet sidecar owns the listener")
}
func (*Provider) NetworkCost(transport.Candidate) transport.NetworkCost {
	return transport.NetworkCost{Internet: true}
}
func (*Provider) Close() error { return nil }
