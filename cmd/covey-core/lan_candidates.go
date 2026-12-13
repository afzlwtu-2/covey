// Finds a paired device on this LAN: saved endpoints on this subnet, the same hosts and the
// default gateway on the well-known port, and mDNS, all tried at once with a short stagger, with
// an error that says what was tried instead of the last refusal.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"covey/internal/storage"
	"covey/internal/transport/direct"
)

// lanStagger is the head start each LAN candidate gets before the next one is dialed; a
// candidate that fails starts the next at once.
const lanStagger = 150 * time.Millisecond

// maxLANAttempts bounds one race (saved endpoints, guesses and mDNS answers together).
const maxLANAttempts = 24

// lanPlan is the ordered list of LAN endpoints to try for one peer, and what was left out.
type lanPlan struct {
	Endpoints []string
	// OtherNetworks counts saved endpoints outside this LAN (another Wi-Fi, an old hotspot).
	OtherNetworks int
	Gateway       string
}

// planLAN orders where peer's agent may answer on dp's LAN: explicit endpoints first, then
// saved ones (newest first), then each saved host and the default gateway on the well-known
// port. A phone that hosts the hotspot is the laptop's gateway, so the laptop reaches it
// without mDNS, which phone hotspots often do not forward.
func planLAN(store *storage.Store, peer string, dp *direct.Provider, gateway netip.Addr, explicit ...string) lanPlan {
	var plan lanPlan
	seen := map[string]bool{}
	hosts := []string{}
	add := func(ep string) {
		ep = strings.TrimSpace(ep)
		if ep == "" || seen[ep] {
			return
		}
		seen[ep] = true
		if dp == nil || dp.Check(ep) != nil {
			plan.OtherNetworks++
			return
		}
		plan.Endpoints = append(plan.Endpoints, ep)
		if h, _, err := net.SplitHostPort(ep); err == nil && !containsString(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	for _, ep := range explicit {
		add(ep)
	}
	if store != nil {
		if recs, err := store.EndpointRecords(peer); err == nil {
			for _, r := range recs {
				add(r.Endpoint)
			}
		}
	}
	port := strconv.Itoa(defaultLANPort)
	for _, h := range hosts {
		add(net.JoinHostPort(h, port))
	}
	if dp != nil && gateway.IsValid() && gateway != dp.Address && dp.Prefix.Contains(gateway) {
		plan.Gateway = gateway.String()
		add(net.JoinHostPort(plan.Gateway, port))
	}
	return plan
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// endpointError is one failed LAN attempt.
type endpointError struct {
	Endpoint string
	Err      error
}

// raceEndpoints tries initial in order, each lanStagger after the previous one (or at once
// when the previous failed), adds what discover finds while it runs, and returns the first
// success. Later successes are passed to discard. errs lists every failure in order.
func raceEndpoints[T any](ctx context.Context, initial []string, discover func(context.Context) []string,
	try func(context.Context, string) (T, error), discard func(T)) (T, string, []endpointError) {
	var zero T
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan raceResult[T], maxLANAttempts)
	seen := map[string]bool{}
	var todo []string
	queue := func(eps []string, front bool) {
		var fresh []string
		for _, ep := range eps {
			if ep != "" && !seen[ep] && len(seen) < maxLANAttempts {
				seen[ep] = true
				fresh = append(fresh, ep)
			}
		}
		if front {
			todo = append(fresh, todo...)
		} else {
			todo = append(todo, fresh...)
		}
	}
	queue(initial, false)
	var found chan []string
	if discover != nil {
		found = make(chan []string, 1)
		go func() { found <- discover(ctx) }()
	}
	next := time.NewTimer(0)
	defer next.Stop()
	inflight := 0
	var errs []endpointError
	launch := func() {
		if len(todo) == 0 {
			return
		}
		ep := todo[0]
		todo = todo[1:]
		inflight++
		go func() {
			v, err := try(ctx, ep)
			results <- raceResult[T]{v, ep, err}
		}()
		if len(todo) > 0 {
			next.Reset(lanStagger)
		}
	}
	for {
		if inflight == 0 && len(todo) == 0 && found == nil {
			return zero, "", errs
		}
		select {
		case <-ctx.Done():
			go drainLate(results, inflight, discard)
			errs = append(errs, endpointError{Err: ctx.Err()})
			return zero, "", errs
		case <-next.C:
			launch()
		case eps := <-found:
			found = nil
			// mDNS answers are fresh: they go before the remaining guesses.
			queue(eps, true)
			if inflight == 0 {
				launch()
			}
		case r := <-results:
			inflight--
			if r.err == nil {
				cancel()
				go drainLate(results, inflight, discard)
				return r.v, r.ep, errs
			}
			errs = append(errs, endpointError{Endpoint: r.ep, Err: r.err})
			if inflight == 0 {
				launch()
			}
		}
	}
}

type raceResult[T any] struct {
	v   T
	ep  string
	err error
}

// drainLate waits for the n attempts still running and discards any that succeeded late.
func drainLate[T any](results <-chan raceResult[T], n int, discard func(T)) {
	for range n {
		if r := <-results; r.err == nil && discard != nil {
			discard(r.v)
		}
	}
}

// isRefused reports a TCP reset: nothing listens on that address and port any more.
func isRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }

// shortReason turns a dial error into a few words for a summary.
func shortReason(err error) string {
	var ne net.Error
	switch {
	case err == nil:
		return "ok"
	case isRefused(err):
		return "refused"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "no answer"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 && i+2 < len(msg) {
		msg = msg[i+2:]
	}
	if len(msg) > 60 {
		msg = msg[:60] + "…"
	}
	return msg
}

// lanFailure explains a failed LAN race in one sentence a person can act on.
func lanFailure(dp *direct.Provider, plan lanPlan, errs []endpointError, discovered bool) error {
	where := "this LAN"
	if dp != nil {
		where = dp.Interface + " " + dp.Prefix.String()
	}
	var parts []string
	for _, e := range errs {
		if e.Endpoint == "" {
			continue
		}
		if len(parts) == 4 {
			parts = append(parts, fmt.Sprintf("%d more", len(errs)-4))
			break
		}
		parts = append(parts, e.Endpoint+" "+shortReason(e.Err))
	}
	msg := "no answer from the device on " + where
	if len(parts) > 0 {
		msg += " (tried " + strings.Join(parts, ", ") + ")"
	} else {
		msg += " (no saved address on this network"
		if discovered {
			msg += " and mDNS found nothing"
		}
		msg += ")"
	}
	if plan.OtherNetworks > 0 {
		msg += fmt.Sprintf("; %d saved address(es) belong to another network", plan.OtherNetworks)
	}
	return errors.New(msg)
}

// lanGateway is the default gateway on iface: Android's own report (the app writes it, since
// /proc/net/route and netlink are closed to apps), else the kernel route table.
func lanGateway(state, iface string) netip.Addr {
	if state == "" {
		// No state folder: only the kernel table (never a relative path).
	} else if route, err := readAndroidAgentRoute(state); err == nil && route.Interface == iface {
		if a, err := netip.ParseAddr(route.Gateway); err == nil && a.Is4() {
			return a
		}
	}
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return netip.Addr{}
	}
	return parseRouteGateway(string(data), iface)
}

// parseRouteGateway reads the default route's gateway for iface from /proc/net/route text.
func parseRouteGateway(table, iface string) netip.Addr {
	for _, line := range strings.Split(table, "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != iface || f[1] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(f[2])
		if err != nil || len(b) != 4 {
			continue
		}
		a := netip.AddrFrom4([4]byte{b[3], b[2], b[1], b[0]})
		if !a.IsUnspecified() {
			return a
		}
	}
	return netip.Addr{}
}
