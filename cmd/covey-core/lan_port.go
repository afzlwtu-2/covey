// The agent's LAN port: one well-known port (8731) on every network, so a paired device that
// moved to a new network can reach it at a guessed address (the gateway, a known host) without
// mDNS, and saved endpoints stay valid after a rebind.
package main

import (
	"context"
	"errors"
	"net"
	"strconv"
	"syscall"

	"covey/internal/transport/direct"
)

// defaultLANPort is the port every Covey agent prefers on its LAN address.
const defaultLANPort = 8731

// lanListenPorts lists the ports to try for the primary LAN listener. An explicit port is
// used as given. Port 0 (the Android app's main agent) used to mean a new random port on
// every rebind, which left each paired device with dead cached ports; it now means "the
// well-known port, or a random one only when that is taken".
func lanListenPorts(requested int, separateLoopback bool) []int {
	if separateLoopback {
		// The Android app keeps a separate, stable loopback listener across LAN
		// changes. The primary listener must not take that listener's port.
		return []int{0}
	}
	if requested > 0 {
		return []int{requested}
	}
	return []int{defaultLANPort, 0}
}

// listenLAN binds dp's address on the first free port of ports. release, when not nil, is
// called once before retrying a port that is busy: it closes this agent's previous listener
// on the same address (an Android network change that kept the IP), which still holds it.
func listenLAN(ctx context.Context, dp *direct.Provider, ports []int, release func(addr string) bool) (net.Listener, error) {
	var errs []error
	for _, port := range ports {
		addr := net.JoinHostPort(dp.Address.String(), strconv.Itoa(port))
		ln, err := dp.Listen(ctx, addr)
		if err != nil && port != 0 && errors.Is(err, syscall.EADDRINUSE) && release != nil && release(addr) {
			ln, err = dp.Listen(ctx, addr)
		}
		if err == nil {
			return ln, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}
