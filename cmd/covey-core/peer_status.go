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
	"covey/internal/peerlink"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
)

type peerReading struct {
	*transport.Candidate
	Capabilities    *protocol.DeviceCapabilities `json:"capabilities,omitempty"`
	Software        *protocol.Software           `json:"software,omitempty"`
	Features        []string                     `json:"features,omitempty"`
	DesktopReason   string                       `json:"desktop_unavailable,omitempty"`
	LastHandshakeAt int64                        `json:"last_handshake_at"`
	LastTransport   string                       `json:"last_handshake_transport,omitempty"`
	Status          string                       `json:"status,omitempty"`
	OS              string                       `json:"os,omitempty"`
	// Kind is the device kind it last reported (protocol.DeviceKindServer for a server agent).
	Kind string `json:"kind,omitempty"`
}

type peerStatusMode string

const (
	peerStatusLocal   peerStatusMode = "local"
	peerStatusCheck   peerStatusMode = "check"
	peerStatusRefresh peerStatusMode = "refresh"
)

func peerContactReading(s *storage.Store, state, peer string) peerReading {
	last := s.LastPeerContact(peer)
	at := last.At
	transport := last.Transport
	liveOpen := false
	if state != "" {
		if links, err := peerlink.Read(state, peer, time.Now()); err == nil {
			for _, l := range links {
				if l.Open && l.Seen > 0 {
					liveOpen = true
					if l.Seen > at {
						at = l.Seen
						if norm := peerlink.NormalizeTransport(l.Transport); norm != "" {
							transport = norm
						}
					}
				}
			}
		}
	}
	status := "unverified"
	if liveOpen {
		status = "online"
	} else if last.OS == "android" {
		status = "sleeping"
	}
	return peerReading{LastHandshakeAt: at / 1000, LastTransport: transport, Status: status, OS: last.OS, Kind: s.PeerKind(peer)}
}

// Passive status ("local") checks LAN only so an awake foreground Android phone is
// detected immediately without touching the relay or sending FCM. "check" also checks
// overlays and connects over the relay only if the peer is already online there (zero
// FCM wake). Only "refresh" may wake a sleeping phone through the relay.
func readPeerStatus(ctx context.Context, s *storage.Store, id *auth.Identity, peer, state, iface, cidr string, mode peerStatusMode) (peerReading, error) {
	preference := "lan"
	connection, err := s.Connection(peer, nil)
	if err != nil {
		return peerReading{}, err
	}
	if err := netgw.CheckDial(ctx, s, peer); err != nil {
		return peerReading{}, err
	}
	last := peerContactReading(s, state, peer)
	saved := normalizeAgentSSHTransport(connection.PreferredTransport)
	switch mode {
	case peerStatusRefresh:
		preference = saved
	case peerStatusCheck:
		preference = saved
		// If this peer's OS is already known, never send an FCM push wake on a Home refresh:
		// check LAN, overlays, and already-online relay presence only. When OS has never
		// been recorded yet (e.g. first refresh after upgrade), allow one wake handshake
		// to learn OS and verify whether the device is on local LAN or remote relay.
		if last.OS != "" {
			ctx = netgw.NoPushWake(ctx)
		}
	default: // peerStatusLocal
		if saved != "" && saved != "lan" {
			if last.OS == "android" || last.LastHandshakeAt > 0 {
				return last, nil
			}
			return peerReading{}, errors.New("peer prefers a non-LAN route")
		}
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
		if mode != peerStatusRefresh && !errors.Is(err, netgw.ErrBlocked) {
			if mode == peerStatusLocal && last.Status == "online" {
				// An open authenticated peer link (for example, an active hosted chat stream)
				// is live right now even though it is not on this LAN.
				return last, nil
			}
			if mode == peerStatusLocal && last.LastTransport == "relay" {
				// Not on this LAN does not mean sleeping when the peer was last reached remotely
				// over a relay (e.g. an older phone always online on relay, or a foreground phone
				// on mobile data). Refresh Home ("check") verifies live relay presence without FCM.
				last.Status = "unverified"
				return last, nil
			}
			if last.OS == "android" || (mode == peerStatusLocal && last.LastHandshakeAt > 0) {
				return last, nil
			}
		}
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
	os, kind := "", ""
	if device.Capabilities != nil {
		os, kind = device.Capabilities.OS, device.Capabilities.Kind
	}
	notePeerKind(s, state, peer, kind)
	normTransport := peerlink.NormalizeTransport(use.cand.Transport)
	if normTransport == "" {
		normTransport = use.cand.Transport
	}
	s.RecordPeerContact(peer, normTransport, os, handshake)
	_ = s.RecordPeerSSHName(peer, device.SSHName)
	recordPeerSSHHostKey(s, state, peer, device.SSHHostKey)
	recordPeerLinks(s, state, peer, device.Capabilities)
	if connection.LastMiBPerSecond > 0 {
		use.cand.MiBPerSecond = connection.LastMiBPerSecond
		use.cand.BytesPerSecond = connection.LastMiBPerSecond * 1024 * 1024
	}
	return peerReading{
		Candidate: &use.cand, Capabilities: device.Capabilities, Software: device.Software,
		Features: device.Features, DesktopReason: device.DesktopUnavailable,
		LastHandshakeAt: handshake.Unix(), LastTransport: normTransport, OS: os, Kind: kind,
	}, nil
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
	_ = s.RecordVerifiedEndpoint(peer, "lan", ep)
	return result.route, result.dev, true
}
