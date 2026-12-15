// Package netgw applies local outbound policy before Covey opens a peer stream or sends a request.
package netgw

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"covey/internal/netstats"
	"covey/internal/peerlink"
	"covey/internal/storage"
	"covey/internal/transport"
)

var ErrBlocked = errors.New("blocked by this device's network rules")

const All = "all"

var features = []string{All, "files", "chat", "ssh", "desktop", "alerts", "operator", "tools"}

// Features returns the rule names supported by this version of the gateway.
func Features() []string { return slices.Clone(features) }

// Feature identifies the purpose of a request independently of its transport.
func Feature(path string) string {
	switch {
	case strings.HasPrefix(path, "/v1/chat/updates"):
		return "tools"
	case strings.HasPrefix(path, "/v1/chat/projects"):
		return "files"
	case strings.HasPrefix(path, "/v1/chat"):
		return "chat"
	case strings.HasPrefix(path, "/v1/alerts"), strings.HasPrefix(path, "/v1/agents"):
		return "alerts"
	case strings.HasPrefix(path, "/v1/operate"), strings.HasPrefix(path, "/v1/dev"):
		return "operator"
	case strings.HasPrefix(path, "/v1/tools"):
		return "tools"
	}
	if service := netstats.ServiceForPath(path); service != netstats.ServiceCovey {
		return service
	}
	return "device"
}

type featureKey struct{}
type localOnlyKey struct{}
type noPushWakeKey struct{}

// LocalOnly limits passive peer status checks to LAN. In particular, they
// cannot open a relay stream and request an Android push wake.
func LocalOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, localOnlyKey{}, true)
}

// NoPushWake allows direct/overlay routes and connecting through the relay only
// when the peer is already online there, so status checks never trigger FCM wakes.
func NoPushWake(ctx context.Context) context.Context {
	return context.WithValue(ctx, noPushWakeKey{}, true)
}

// IsNoPushWake reports whether relay dials must verify live presence instead of waking.
func IsNoPushWake(ctx context.Context) bool {
	return ctx.Value(noPushWakeKey{}) == true
}

func WithFeature(ctx context.Context, feature string) context.Context {
	return context.WithValue(ctx, featureKey{}, feature)
}

func dialFeature(ctx context.Context) string {
	if feature, _ := ctx.Value(featureKey{}).(string); feature != "" {
		return feature
	}
	return "device"
}

// CheckDial can short-circuit route discovery using the same feature as the dial.
func CheckDial(ctx context.Context, s *storage.Store, peer string) error {
	return Check(ctx, s, peer, dialFeature(ctx))
}

// Check also runs before requests that can reuse an already-open HTTP connection.
func Check(ctx context.Context, s *storage.Store, peer, feature string) error {
	blocked, err := s.OutboundBlocked(ctx, peer, feature)
	if err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w (%s)", ErrBlocked, feature)
	}
	return nil
}

// AllowsTransport is shared by route selection and the final peer dial.
func AllowsTransport(policy map[string]bool, route string) bool {
	route = peerlink.NormalizeTransport(route)
	if route == "lan" {
		route = "direct"
	}
	if allowed, known := policy["network_"+route]; known && !allowed {
		return false
	}
	usb, set := policy["network_usb"]
	return route != "adb" || !set || usb
}

// Dial opens the candidate through its provider after checking both the feature and route.
// The provider still binds the appropriate interface and accounts for its physical bytes.
func Dial(ctx context.Context, s *storage.Store, c transport.Candidate, open func(context.Context, transport.Candidate) (net.Conn, error)) (net.Conn, error) {
	if ctx.Value(localOnlyKey{}) == true && peerlink.NormalizeTransport(c.Transport) != "lan" {
		return nil, fmt.Errorf("%w (local status check)", ErrBlocked)
	}
	feature := dialFeature(ctx)
	if err := CheckDial(ctx, s, c.DeviceID); err != nil {
		return nil, err
	}
	policy, err := s.NetworkPolicy(ctx, nil)
	if err != nil {
		return nil, err
	}
	if !AllowsTransport(policy, c.Transport) {
		return nil, fmt.Errorf("%w (%s route)", ErrBlocked, c.Transport)
	}
	conn, err := open(ctx, c)
	if err == nil {
		meter := netstats.MeterOf(conn)
		meter.SetPeerFeature(c.DeviceID, feature)
		switch feature {
		case "files", "ssh", "desktop":
			meter.SetService(feature)
		}
	}
	return conn, err
}
