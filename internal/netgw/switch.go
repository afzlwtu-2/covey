// Coordinates unified peer link/transport switching and pauses concurrent requests while a dropped route recovers.
package netgw

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"covey/internal/storage"
	"covey/internal/transport"
)

// DefaultSwitchHold is the maximum time requests pause while the gateway re-establishes a link.
const DefaultSwitchHold = 8 * time.Second

// DefaultWakeHold is the maximum time requests pause while the gateway wakes a sleeping peer
// (for example via covey-relay FCM push) and waits for it to come back online.
const DefaultWakeHold = 35 * time.Second

type recoverySlot struct {
	done chan struct{}
	hold time.Duration
}

// LinkSwitcher coordinates transport/link recovery and background peer wakeups per peer so
// requests pause briefly instead of failing immediately during a Wi-Fi, hotspot, Tailscale,
// WireGuard, relay switchover, or when a sleeping phone needs to be woken up.
type LinkSwitcher struct {
	Hold     time.Duration
	WakeHold time.Duration

	mu        sync.Mutex
	epoch     uint64
	switching map[string]*recoverySlot
	lastRoute map[string]string
}

// NewLinkSwitcher creates a switcher with the given maximum pause hold (default DefaultSwitchHold).
func NewLinkSwitcher(hold time.Duration) *LinkSwitcher {
	if hold <= 0 {
		hold = DefaultSwitchHold
	}
	return &LinkSwitcher{
		Hold:      hold,
		WakeHold:  DefaultWakeHold,
		switching: map[string]*recoverySlot{},
		lastRoute: map[string]string{},
	}
}

// DefaultSwitcher is the process-wide unified gateway link switcher.
var DefaultSwitcher = NewLinkSwitcher(DefaultSwitchHold)

// NotifyNetworkChange signals that a host interface or route changed (e.g. Wi-Fi ↔ hotspot),
// invalidating cached transport assumptions and bumping the recovery epoch.
func (sw *LinkSwitcher) NotifyNetworkChange() {
	sw.mu.Lock()
	sw.epoch++
	clear(sw.lastRoute)
	sw.mu.Unlock()
}

// Epoch returns the current network change generation.
func (sw *LinkSwitcher) Epoch() uint64 {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.epoch
}

// WaitIfSwitching pauses until any in-progress link recovery or peer wake for peer completes,
// ctx ends, or the active slot's hold expires. Returns nil when ready to proceed.
func (sw *LinkSwitcher) WaitIfSwitching(ctx context.Context, peer string) error {
	if peer == "" {
		return nil
	}
	sw.mu.Lock()
	slot := sw.switching[peer]
	sw.mu.Unlock()
	if slot == nil {
		return nil
	}
	hold := slot.hold
	if hold <= 0 {
		hold = sw.Hold
	}
	timer := time.NewTimer(hold)
	defer timer.Stop()
	select {
	case <-slot.done:
		return nil
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// BeginRecovery enters singleflight recovery for peer using sw.Hold.
func (sw *LinkSwitcher) BeginRecovery(ctx context.Context, peer string) (finish func(route string), waited bool, err error) {
	return sw.BeginRecoveryWithHold(ctx, peer, sw.Hold)
}

// BeginRecoveryWithHold enters singleflight recovery/wake for peer with the given hold window.
// If another caller is already recovering or waking peer, it waits for that recovery to finish
// and returns (nil, true, err). Otherwise it returns a finish callback the caller must defer.
func (sw *LinkSwitcher) BeginRecoveryWithHold(ctx context.Context, peer string, hold time.Duration) (finish func(route string), waited bool, err error) {
	if hold <= 0 {
		hold = sw.Hold
	}
	sw.mu.Lock()
	if slot := sw.switching[peer]; slot != nil {
		sw.mu.Unlock()
		err := sw.WaitIfSwitching(ctx, peer)
		return nil, true, err
	}
	slot := &recoverySlot{done: make(chan struct{}), hold: hold}
	sw.switching[peer] = slot
	sw.mu.Unlock()
	var once sync.Once
	return func(route string) {
		once.Do(func() {
			sw.mu.Lock()
			if route != "" {
				sw.lastRoute[peer] = route
			}
			delete(sw.switching, peer)
			close(slot.done)
			sw.mu.Unlock()
		})
	}, false, nil
}

// RecoverPeer coordinates a peer dial/wake via singleflight so concurrent callers (file
// browsing, video range reads, chats) coalesce behind one wake instead of failing or sending
// duplicate push wakes. When dial succeeds, concurrent waiters wake immediately and reuse the
// now-awake peer. Respects IsNoPushWake and non-transient errors.
func (sw *LinkSwitcher) RecoverPeer(
	ctx context.Context,
	peer string,
	dial func(context.Context) (net.Conn, string, error),
) (net.Conn, string, error) {
	if peer == "" || IsNoPushWake(ctx) {
		return dial(ctx)
	}
	hold := sw.WakeHold
	if hold <= 0 {
		hold = DefaultWakeHold
	}
	finish, waited, werr := sw.BeginRecoveryWithHold(ctx, peer, hold)
	if werr != nil {
		return nil, "", werr
	}
	if waited {
		return dial(ctx)
	}
	conn, route, err := dial(ctx)
	if err == nil {
		finish(route)
		return conn, route, nil
	}
	finish("")
	return nil, "", err
}

// DialWithSwitch dials peer across ordered candidates through netgw.Dial, pausing concurrent
// callers while a dropped link switches to a working transport.
func (sw *LinkSwitcher) DialWithSwitch(
	ctx context.Context,
	s *storage.Store,
	peer string,
	candidates func(context.Context) ([]transport.Candidate, error),
	open func(context.Context, transport.Candidate) (net.Conn, error),
) (net.Conn, transport.Candidate, error) {
	if err := sw.WaitIfSwitching(ctx, peer); err != nil {
		return nil, transport.Candidate{}, err
	}
	tryAll := func(cctx context.Context) (net.Conn, transport.Candidate, error) {
		list, err := candidates(cctx)
		if err != nil {
			return nil, transport.Candidate{}, err
		}
		var lastErr error
		for _, c := range list {
			conn, derr := Dial(cctx, s, c, open)
			if derr == nil {
				sw.mu.Lock()
				sw.lastRoute[peer] = c.Transport
				sw.mu.Unlock()
				return conn, c, nil
			}
			lastErr = derr
			if errors.Is(derr, ErrBlocked) || errors.Is(derr, storage.ErrDenied) {
				if len(list) == 1 {
					return nil, transport.Candidate{}, derr
				}
			}
		}
		if lastErr == nil {
			lastErr = errors.New("no route candidates available")
		}
		return nil, transport.Candidate{}, lastErr
	}

	conn, chosen, err := tryAll(ctx)
	if err == nil || !IsTransientLinkError(err) || ctx.Err() != nil {
		return conn, chosen, err
	}

	finish, waited, werr := sw.BeginRecovery(ctx, peer)
	if werr != nil {
		return nil, transport.Candidate{}, werr
	}
	if waited {
		return tryAll(ctx)
	}
	defer finish("")

	// Re-probe with short backoff inside the bounded Hold window until a link settles.
	deadline := time.Now().Add(sw.Hold)
	for attempt := 0; time.Now().Before(deadline) && ctx.Err() == nil; attempt++ {
		if attempt > 0 {
			wait := min(time.Duration(attempt)*250*time.Millisecond, time.Second)
			t := time.NewTimer(wait)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return nil, transport.Candidate{}, ctx.Err()
			}
		}
		conn, chosen, err = tryAll(ctx)
		if err == nil {
			finish(chosen.Transport)
			return conn, chosen, nil
		}
		if !IsTransientLinkError(err) {
			return nil, transport.Candidate{}, err
		}
	}
	return nil, transport.Candidate{}, err
}

// IsTransientLinkError reports whether err is a link/network drop that may recover after
// switching transports (never a policy block, auth denial, or caller cancellation).
func IsTransientLinkError(err error) bool {
	if err == nil || errors.Is(err, ErrBlocked) || errors.Is(err, storage.ErrDenied) || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"connection reset", "broken pipe", "network is unreachable",
		"no route to host", "connection refused", "i/o timeout",
		"use of closed network connection", "eof",
		"device not found on this lan", "no reachable covey endpoint",
		"unreachable", "peer offline", "peer is offline",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
