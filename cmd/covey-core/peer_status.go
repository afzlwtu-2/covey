// Reads a paired device's current capabilities and battery via the same gateway as chat and SSH.
package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/netgw"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
)

type peerReading struct {
	transport.Candidate
	Capabilities    *protocol.DeviceCapabilities `json:"capabilities,omitempty"`
	Software        *protocol.Software           `json:"software,omitempty"`
	Features        []string                     `json:"features,omitempty"`
	DesktopReason   string                       `json:"desktop_unavailable,omitempty"`
	LastHandshakeAt int64                        `json:"last_handshake_at"`
}

// Passive status can probe the local LAN but cannot open a relay stream. An explicit
// refresh may use any configured route and wake an unreachable phone through the relay.
func readPeerStatus(ctx context.Context, s *storage.Store, id *auth.Identity, peer, state, iface, cidr string, demand bool) (peerReading, error) {
	preference := "lan"
	connection, err := s.Connection(peer, nil)
	if err != nil {
		return peerReading{}, err
	}
	saved := normalizeAgentSSHTransport(connection.PreferredTransport)
	if demand {
		preference = saved
	} else if saved != "" && saved != "lan" {
		return peerReading{}, errors.New("peer prefers a non-LAN route")
	} else {
		ctx = netgw.LocalOnly(ctx)
	}
	// The saved active transport is evidence from a prior connection, not a preference.
	var use linkUse
	var device protocol.Device
	err = peerJSON(ctx, func(ctx context.Context, peer string) (net.Conn, error) {
		conn, route, err := dialPeerRoute(ctx, mtlsPeerDial, s, id, peer, state, iface, cidr,
			"", "auto", "auto", preference == "wireguard", preference, "")
		use = route
		return conn, err
	}, peer, http.MethodGet, "/v1/device", nil, &device)
	if err != nil {
		return peerReading{}, err
	}
	if device.ID != peer || device.Version != 1 {
		return peerReading{}, errors.New("authenticated identity mismatch")
	}
	// Multicast may be unavailable (for example, a phone hotspot). Reuse this
	// authenticated response to learn the direct address without a second relay dial.
	if preference == "" && device.Capabilities != nil && use.cand.Transport != "lan" {
		if route, fresh, ok := verifyAdvertisedLAN(ctx, s, id, peer, iface, cidr, device.Capabilities.LANEndpoints); ok {
			use, device = route, fresh
		}
	}
	if use.refresh != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		if c, err := use.refresh(probeCtx, use.cand); err == nil {
			use.cand = c
		}
		cancel()
	}
	handshake := time.Now().UTC()
	s.RecordHandshake(peer, handshake)
	_ = s.RecordPeerSSHName(peer, device.SSHName)
	recordPeerSSHHostKey(s, state, peer, device.SSHHostKey)
	if connection.LastMiBPerSecond > 0 {
		use.cand.MiBPerSecond = connection.LastMiBPerSecond
		use.cand.BytesPerSecond = connection.LastMiBPerSecond * 1024 * 1024
	}
	return peerReading{use.cand, device.Capabilities, device.Software, device.Features, device.DesktopUnavailable, handshake.Unix()}, nil
}

func verifyAdvertisedLAN(ctx context.Context, s *storage.Store, id *auth.Identity, peer, iface, cidr string, endpoints []string) (linkUse, protocol.Device, bool) {
	if len(endpoints) == 0 {
		return linkUse{}, protocol.Device{}, false
	}
	dp, err := direct.NewCIDR(iface, cidr)
	if err != nil {
		return linkUse{}, protocol.Device{}, false
	}
	policy, err := s.NetworkPolicy(ctx, nil)
	if err != nil || !netgw.AllowsTransport(policy, "lan") {
		return linkUse{}, protocol.Device{}, false
	}
	var local []string
	for _, ep := range endpoints {
		if dp.Check(ep) == nil {
			local = append(local, ep)
		}
	}
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	type hit struct {
		route linkUse
		dev   protocol.Device
	}
	result, ep, _ := raceEndpoints(ctx, local, nil, func(ctx context.Context, ep string) (hit, error) {
		c := transport.Candidate{DeviceID: peer, Endpoint: ep, Interface: iface, Transport: dp.ID(), Direct: true, Cost: dp.NetworkCost(transport.Candidate{})}
		cl := client.New(id, s, dp, c)
		defer cl.Close()
		var dev protocol.Device
		start := time.Now()
		if err := cl.JSON(ctx, "/v1/device", nil, &dev); err != nil {
			return hit{}, err
		}
		if dev.ID != peer || dev.Version != 1 {
			return hit{}, errors.New("authenticated identity mismatch")
		}
		c.RTT = time.Since(start)
		return hit{linkUse{cand: c}, dev}, nil
	}, func(hit) {})
	if ep == "" {
		return linkUse{}, protocol.Device{}, false
	}
	network := dp.Interface + ":" + dp.Address.String() + ":" + dp.Prefix.String()
	_ = s.CacheEndpoint(peer, network, ep)
	return result.route, result.dev, true
}
