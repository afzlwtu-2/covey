// Moves long-lived relay streams (Agent SSH terminals, the agent's chat proxy) to a direct route once one answers, and gives that route a longer head start on the next race.
package main

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"covey/internal/auth"
	"covey/internal/netgw"
	"covey/internal/storage"
	"covey/internal/transport"
)

// mtlsPeerDial opens a plain mTLS stream to a paired device's agent over p.
func mtlsPeerDial(ctx context.Context, id *auth.Identity, s *storage.Store, p transport.Provider, c transport.Candidate) (net.Conn, error) {
	if peer, err := s.Peer(c.DeviceID); err != nil || peer.Status != "paired" {
		return nil, storage.ErrDenied
	}
	raw, err := netgw.Dial(ctx, s, c, p.Dial)
	if err != nil {
		return nil, err
	}
	conn := tls.Client(raw, id.ClientTLS(c.DeviceID))
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// directProbeSchedule spaces the checks for a direct route while a stream rides the relay:
// soon after a network change (a laptop joining a hotspot), then about once a minute.
var directProbeSchedule = []time.Duration{8 * time.Second, 12 * time.Second, 20 * time.Second, 30 * time.Second, 45 * time.Second, 60 * time.Second}

// directHintFresh is how long a verified direct route gets the longer head start.
const directHintFresh = 2 * time.Minute

// directHeadStart is the relay's head start after a direct route was just verified, so a
// slow handshake on the reconnect does not land on the relay again.
const directHeadStart = 6 * time.Second

func directHintPath(state, peer string) string {
	return filepath.Join(state, "links", "direct-ok-"+peer)
}

// noteDirectWorks records that a direct route to peer answered just now.
func noteDirectWorks(state, peer string) {
	if state == "" || len(peer) != 64 {
		return
	}
	path := directHintPath(state, peer)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600)
}

// directRecentlyWorked reports whether a direct route to peer answered within directHintFresh.
func directRecentlyWorked(state, peer string, now time.Time) bool {
	if state == "" || len(peer) != 64 {
		return false
	}
	data, err := os.ReadFile(directHintPath(state, peer))
	if err != nil {
		return false
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(at, 0))
	return age >= 0 && age < directHintFresh
}

// probeDirect is one check: a verified mTLS handshake with peer's agent on this device's
// current LAN. It reports whether that worked.
var probeDirect = func(ctx context.Context, s *storage.Store, id *auth.Identity, peer, state, iface, cidr string) bool {
	if iface == "" || cidr == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	conn, _, _, err := dialAgentStreamDirect(ctx, mtlsPeerDial, s, id, peer, state, iface, cidr, "", "auto", "auto", false, "lan", "")
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// waitForDirect checks for a direct route to peer until one answers (true), ctx ends or
// keep reports false. lan gives the LAN this device is on at each check.
func waitForDirect(ctx context.Context, s *storage.Store, id *auth.Identity, peer, state string, lan func() (string, string), keep func() bool) bool {
	for i := 0; ; i++ {
		wait := directProbeSchedule[min(i, len(directProbeSchedule)-1)]
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
		if keep != nil && !keep() {
			return false
		}
		iface, cidr := lan()
		if probeDirect(ctx, s, id, peer, state, iface, cidr) {
			noteDirectWorks(state, peer)
			return true
		}
	}
}
