// Right after the agent starts or moves to another LAN, looks for every paired device on the
// new network at once and tells each one this agent's endpoint, so neither side waits for a
// failed dial to a stale address before going direct.
package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/discovery"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/protocol"
)

// rediscoverEvery is the shortest gap between two sweeps; network changes often come in bursts.
const rediscoverEvery = 5 * time.Second

var (
	rediscoverMu   sync.Mutex
	rediscoverLast time.Time
)

// rediscoverPeers finds each paired device on iface/cidr and caches the endpoint that
// answered. Each request carries this agent's endpoint (client.SetAnnounce), which the peer
// saves for its own next dial. It reports how many devices answered.
func rediscoverPeers(ctx context.Context, s *storage.Store, id *auth.Identity, state, iface, cidr string) int {
	dp, err := direct.NewCIDR(iface, cidr)
	if err != nil || dp.Address.IsLoopback() {
		return 0
	}
	if policy, err := s.NetworkPolicy(ctx, nil); err == nil {
		if allowed, known := policy["network_direct"]; known && !allowed {
			return 0
		}
	}
	rediscoverMu.Lock()
	if time.Since(rediscoverLast) < rediscoverEvery {
		rediscoverMu.Unlock()
		return 0
	}
	rediscoverLast = time.Now()
	rediscoverMu.Unlock()

	dp.Discovery = func(dctx context.Context) ([]transport.Candidate, error) { return discovery.Browse(dctx, dp) }
	peers, err := s.Peers()
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := 0
	for _, p := range peers {
		if p.Status != "paired" {
			continue
		}
		wg.Add(1)
		go func(peer string) {
			defer wg.Done()
			cl, _, err := raceLAN(ctx, s, peer, state, dp, nil, func(ctx context.Context, c transport.Candidate) (*client.Client, error) {
				cl := client.New(id, s, dp, c)
				var dev protocol.Device
				if err := cl.JSON(ctx, "/v1/device", nil, &dev); err != nil {
					cl.Close()
					return nil, err
				}
				if dev.ID != peer {
					cl.Close()
					return nil, errors.New("authenticated identity mismatch")
				}
				recordPeerSSHHostKey(s, state, peer, dev.SSHHostKey)
				return cl, nil
			})
			if err == nil {
				cl.Close()
				mu.Lock()
				found++
				mu.Unlock()
			}
		}(p.ID)
	}
	wg.Wait()
	return found
}
