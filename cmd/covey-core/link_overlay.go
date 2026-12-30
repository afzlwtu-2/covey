//go:build !slim || tailnet || wireguard

// Listens on this computer's addresses in a tunnel the system runs (Tailscale's daemon, WireGuard in the kernel) and hands the connections to Covey.
package main

import (
	"context"
	"covey/internal/links"
	"covey/internal/server"
	"covey/internal/tailnetipc"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	overlayPort     = "8731"
	overlayInterval = 8 * time.Second
)

type overlay struct {
	link      string
	addresses func(ctx context.Context) []netip.Addr
	// listen may confine the listener to the tunnel and then name the tags of a connection.
	listen func(ctx context.Context, address string) (net.Listener, server.TailnetTagSource, error)

	mu       sync.Mutex
	bindings map[string]net.Listener // nil: the agent's own listener has this address
}

// run follows the addresses until ctx ends.
func (o *overlay) run(e *agentEnv) (wait func()) {
	if runtime.GOOS != "linux" || *e.flags.port <= 0 {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer o.keep(nil)
		tick := time.NewTicker(overlayInterval)
		defer tick.Stop()
		for {
			o.refresh(e)
			select {
			case <-e.ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return func() { <-done }
}

// keep closes the listeners of addresses that are gone.
func (o *overlay) keep(wanted []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for address, ln := range o.bindings {
		if !slices.Contains(wanted, address) {
			if ln != nil {
				_ = ln.Close()
			}
			delete(o.bindings, address)
		}
	}
}

func (o *overlay) refresh(e *agentEnv) {
	port := strconv.Itoa(*e.flags.port)
	primary := ""
	if _, cidr := e.route(); cidr != "" {
		if p, err := netip.ParsePrefix(cidr); err == nil {
			primary = net.JoinHostPort(p.Addr().String(), port)
		}
	}
	var wanted []string
	if e.store.ModuleEnabled(o.link) {
		for _, ip := range o.addresses(e.ctx) {
			wanted = append(wanted, net.JoinHostPort(ip.String(), port))
		}
	}
	o.keep(wanted)
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, address := range wanted {
		if ln, exists := o.bindings[address]; exists && (ln == nil) == (address == primary) {
			continue
		} else if ln != nil {
			_ = ln.Close()
		}
		if o.bindings == nil {
			o.bindings = map[string]net.Listener{}
		}
		if address == primary {
			o.bindings[address] = nil
			continue
		}
		ln, source, err := o.listen(e.ctx, address)
		if err != nil {
			delete(o.bindings, address)
			continue
		}
		o.bindings[address] = ln
		go o.accept(e, ln, source)
	}
}

func (o *overlay) accept(e *agentEnv, ln net.Listener, source server.TailnetTagSource) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			in := links.Incoming{Link: o.link, From: c.RemoteAddr().String()}
			if source != nil {
				in.Tags = source(e.ctx, c)
			}
			e.deliver(c, in)
		}()
	}
}

func (o *overlay) endpoints() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []string
	for address := range o.bindings {
		out = append(out, address)
	}
	slices.Sort(out)
	return out
}

func privateOverlayAddress(ip netip.Addr) bool {
	return ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

// helperStatus is how Covey's own node of a link is (Android, or chosen by the owner).
func helperStatus(ctx context.Context, state, role string) links.Reply {
	query, cancel := context.WithTimeout(ctx, 450*time.Millisecond)
	defer cancel()
	control := tailnetipc.Client{Socket: filepath.Join(state, role, "control.sock")}
	status, _, err := control.Exchange(query, tailnetipc.Request{Operation: "status"})
	switch {
	case err != nil:
		return links.Reply{State: links.Off}
	case strings.HasPrefix(status.State, "Running"):
	case status.State == "NeedsLogin":
		return links.Reply{State: links.Login, LoginURL: status.LoginURL}
	default:
		return links.Reply{State: links.Starting}
	}
	out := links.Reply{State: links.Running}
	for _, raw := range status.IPs {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil {
				continue
			}
			ip = prefix.Addr()
		}
		if ip.Is4() && privateOverlayAddress(ip) {
			out.Endpoints = append(out.Endpoints, net.JoinHostPort(ip.String(), overlayPort))
			break
		}
	}
	return out
}

// status prefers the system's tunnel over Covey's own node.
func (o *overlay) status(ctx context.Context, state string) links.Reply {
	if own := o.endpoints(); len(own) > 0 {
		return links.Reply{State: links.Running, Endpoints: own}
	}
	return helperStatus(ctx, state, o.link)
}
