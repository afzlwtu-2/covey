// Counts the app Tailscale node's tunnel, SOCKS proxy and Tailscale SSH bytes for Covey's traffic card.
package main

import (
	"context"
	"sort"
	"time"

	"covey/internal/netstats"
	"tailscale.com/client/local"
)

var (
	tsnetSSHKey   = netstats.Key{Service: netstats.ServiceSSH, Transport: netstats.TransportTailnet, Link: "tsnet", Inner: true}
	tsnetProxyKey = netstats.Key{Service: netstats.ServiceTerminal, Transport: netstats.TransportTailnet, Link: "tsnet", Inner: true}
)

// trafficSampler turns the node's per-peer counters and the proxy totals into netstats deltas.
type trafficSampler struct {
	peers            map[string][2]int64
	proxyRx, proxyTx uint64
}

// peerDelta is how much a counter grew; a counter that went down restarted from zero.
func peerDelta(prev, cur int64) int64 {
	if cur >= prev {
		return cur - prev
	}
	return cur
}

func (t *trafficSampler) sample(ctx context.Context, b *broker, lc *local.Client) {
	if t.peers == nil {
		t.peers = map[string][2]int64{}
	}
	call, cancel := context.WithTimeout(ctx, 3*time.Second)
	st, err := lc.Status(call)
	cancel()
	if err == nil && st != nil {
		var rx, tx int64
		seen := make(map[string][2]int64, len(st.Peer))
		for key, p := range st.Peer {
			k := key.String()
			cur := [2]int64{p.RxBytes, p.TxBytes}
			prev := t.peers[k]
			rx += peerDelta(prev[0], cur[0])
			tx += peerDelta(prev[1], cur[1])
			seen[k] = cur
		}
		t.peers = seen
		netstats.Add(netstats.Key{Service: netstats.ServiceTsnet, Transport: netstats.TransportTailnet, Link: netstats.DefaultLink()}, rx, tx)
	}
	b.mu.Lock()
	proxy := b.socksListener
	b.mu.Unlock()
	_, sessions := activeTailscaleSSHStats()
	byPeer := map[string]int{}
	for _, session := range sessions {
		byPeer[session.Peer]++
	}
	var sshActive []netstats.Activity
	for peer, n := range byPeer {
		sshActive = append(sshActive, netstats.Activity{Service: netstats.ServiceSSH, Direction: netstats.DirectionIn, Peer: peer, Count: n})
	}
	sort.Slice(sshActive, func(i, j int) bool { return sshActive[i].Peer < sshActive[j].Peer })
	netstats.SetActive("tailscale-ssh", sshActive)
	var proxyActive []netstats.Activity
	if proxy != nil {
		if n := proxy.snapshot().Active; n > 0 {
			proxyActive = []netstats.Activity{{Service: netstats.ServiceTerminal, Direction: netstats.DirectionOut, Count: n}}
		}
	}
	netstats.SetActive("socks", proxyActive)
	if proxy != nil {
		rx, tx := proxy.total.rx.Load(), proxy.total.tx.Load()
		if rx < t.proxyRx || tx < t.proxyTx { // a new proxy listener
			t.proxyRx, t.proxyTx = 0, 0
		}
		netstats.Add(tsnetProxyKey, int64(rx-t.proxyRx), int64(tx-t.proxyTx))
		t.proxyRx, t.proxyTx = rx, tx
	}
}

// recordTraffic samples every 5 s and leaves the counts in the Covey state folder.
func recordTraffic(ctx context.Context, b *broker, lc *local.Client, coveyState string) {
	netstats.AutoFlush(coveyState)
	var t trafficSampler
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.sample(context.Background(), b, lc)
			netstats.SetActive("tailscale-ssh", nil)
			netstats.SetActive("socks", nil)
			_ = netstats.Flush(coveyState)
			return
		case <-tick.C:
			t.sample(ctx, b, lc)
			_ = netstats.Flush(coveyState)
		}
	}
}
