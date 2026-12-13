// Says whether a recorded link can still carry a new connection: a closed LAN link to an
// address on another network, or one that no longer answers, must not read as "LAN direct".
package peerlink

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"net/netip"
	"sync"
	"time"
)

// Live states for a recorded link.
const (
	LiveInUse        = "in use"              // a running process holds it
	LiveAnswers      = "answers"             // closed, but its LAN address still accepts connections
	LiveOtherNetwork = "not on this network" // closed, and its LAN address is outside this device's LAN
	LiveNoAnswer     = "not answering"       // closed, and its LAN address refuses or ignores connections
	LiveClosed       = "closed"              // closed overlay or relay link (last used)
)

// ProbeTimeout bounds the reachability check of one closed LAN link. Wi-Fi power saving can
// delay a reply by a second or more, and the checks run in parallel.
const ProbeTimeout = 1500 * time.Millisecond

// Prober dials an endpoint to see whether anything still listens there.
type Prober func(ctx context.Context, endpoint string) error

// TCPProbe is the default Prober: a plain TCP connect, closed at once.
func TCPProbe(ctx context.Context, endpoint string) error {
	var d gwsocket.Dialer
	c, err := d.DialContext(ctx, "tcp4", endpoint)
	if err == nil {
		_ = c.Close()
	}
	return err
}

// Verify fills each link's Live state. lan is this device's current LAN (invalid when it has
// none); probe checks closed LAN links on it (nil skips the check). A link that is not live
// gets its Label and Detail rewritten, so no reader shows a dead address as a direct link.
func Verify(ctx context.Context, links map[string]Link, lan netip.Prefix, probe Prober) map[string]Link {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := make(map[string]Link, len(links))
	mu.Lock()
	for svc, l := range links {
		if l.Open {
			l.Live = LiveInUse
			out[svc] = l
			continue
		}
		if l.Transport != "lan" {
			l.Live = LiveClosed
			out[svc] = l
			continue
		}
		ap, err := netip.ParseAddrPort(l.Endpoint)
		if err != nil || !lan.IsValid() || !lan.Contains(ap.Addr()) {
			out[svc] = stale(l, LiveOtherNetwork, "")
			continue
		}
		if probe == nil {
			out[svc] = l
			continue
		}
		wg.Add(1)
		go func(svc string, l Link) {
			defer wg.Done()
			// The check answers a status question: a caller that gives up early must not
			// turn a reachable link into "not answering".
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ProbeTimeout)
			defer cancel()
			if err := probe(pctx, l.Endpoint); err == nil {
				l.Live = LiveAnswers
			} else {
				l = stale(l, LiveNoAnswer, err.Error())
			}
			mu.Lock()
			out[svc] = l
			mu.Unlock()
		}(svc, l)
	}
	mu.Unlock()
	wg.Wait()
	return out
}

func stale(l Link, why, cause string) Link {
	l.Live = why
	l.Label = "Last: " + l.Label
	l.Tone = ""
	l.Detail = "Last used " + l.Detail + " (" + why + ")"
	if cause != "" {
		l.Detail += ": " + cause
	}
	return l
}
