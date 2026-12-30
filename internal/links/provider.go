// The transport Covey dials with for any link that runs as its own program.
package links

import (
	"context"
	"errors"
	"net"
	"time"

	"covey/internal/netstats"
	"covey/internal/transport"
)

// Provider reaches paired devices through the link that listens on Socket.
type Provider struct {
	Link   string // its name, such as wireguard
	Socket string
	// Start asks Covey's agent to start the link when nothing listens yet.
	Start   func(ctx context.Context) error
	Options map[string]string
	// Network limits streams to one network, when set.
	Network func() (string, error)
	Cost    transport.NetworkCost
}

func (p *Provider) ask(ctx context.Context, req Request) (Reply, net.Conn, error) {
	req.Options = p.Options
	out, c, err := Ask(ctx, p.Socket, req)
	var refused *net.OpError
	if errors.As(err, &refused) && refused.Op == "dial" && p.Start != nil && ctx.Err() == nil {
		if err := p.Start(ctx); err != nil {
			return out, nil, err
		}
		out, c, err = Ask(ctx, p.Socket, req)
	}
	return out, c, err
}

func (p *Provider) ID() string { return p.Link }
func (*Provider) Capabilities() transport.Capabilities {
	return transport.Capabilities{Version: transport.ContractVersion, Streams: true}
}
func (*Provider) DiscoverCandidates(context.Context) ([]transport.Candidate, error) { return nil, nil }

func (p *Provider) Probe(ctx context.Context, c transport.Candidate) (transport.Candidate, error) {
	start := time.Now()
	r, _, err := p.ask(ctx, Request{Op: OpProbe, Peer: c.DeviceID, Endpoint: c.Endpoint})
	if err != nil {
		return c, err
	}
	c.Transport, c.PathKind, c.Relay, c.Direct = p.Link, r.Path, r.Relay, r.Direct
	c.RTT = time.Duration(r.RTTMillis * float64(time.Millisecond))
	c.Observed = start.UTC()
	if r.Endpoint != "" {
		c.Endpoint = r.Endpoint
	}
	c.Cost = p.NetworkCost(c)
	return c, nil
}

func (p *Provider) Dial(ctx context.Context, c transport.Candidate) (net.Conn, error) {
	req := Request{Op: OpDial, Peer: c.DeviceID, Endpoint: c.Endpoint}
	if p.Network != nil {
		network, err := p.Network()
		if err != nil {
			return nil, err
		}
		req.Network = network
	}
	r, conn, err := p.ask(ctx, req)
	if err != nil {
		return nil, &net.OpError{Op: "dial", Net: p.Link, Err: err}
	}
	key := netstats.Key{Transport: p.Link}
	if r.Counted {
		key.Link, key.Inner = p.Link, true
	}
	return netstats.Wrap(conn, key), nil
}

// Status is what the link says about itself.
func (p *Provider) Status(ctx context.Context) (Reply, error) {
	r, _, err := p.ask(ctx, Request{Op: OpStatus})
	return r, err
}

// Online reports whether the peer can be reached without waking it up.
func (p *Provider) Online(ctx context.Context, peer string) bool {
	r, _, err := p.ask(ctx, Request{Op: OpOnline, Peer: peer})
	return err == nil && r.Online
}

func (*Provider) Listen(context.Context, string) (net.Listener, error) {
	return nil, errors.New("the link hands incoming connections over by itself")
}

func (p *Provider) NetworkCost(c transport.Candidate) transport.NetworkCost {
	cost := p.Cost
	cost.Known = cost.Known || c.PathKind != ""
	return cost
}
func (*Provider) Close() error { return nil }
