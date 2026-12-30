// Requests to paired devices over any allowed route, and the running agent's address, shared by Covey and its add-ons.
package main

import (
	"bytes"
	"context"
	"covey/internal/auth"
	"covey/internal/netgw"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/protocol"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// peerAPIError is a refusal from the paired device, with its code.
type peerAPIError struct {
	Status  int
	Code    string
	Message string
}

// HTTPStatus lets internal/agentchat tell a device's refusal from a lost connection.
func (e *peerAPIError) HTTPStatus() int { return e.Status }

// APICode lets internal/agentchat distinguish signin_busy from lease_ended across mTLS.
func (e *peerAPIError) APICode() string { return e.Code }

func (e *peerAPIError) Error() string {
	switch e.Code {
	case "ssh_approval_required":
		return "Turn on Terminal and commands for this device on the other one first."
	case "agents_unavailable":
		return "Covey on that device is too old for the Agents tab; upgrade it first."
	case "agent_gone":
		return "That agent is no longer running."
	}
	if e.Message != "" && e.Message != e.Code {
		return e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// peerJSON makes one mTLS request to a paired device over its best route. If dialing fails
// before any request bytes are sent and the caller still has budget, it retries once to
// absorb a cold Tailscale/DERP wake without ever duplicating a transmitted request.
func peerJSON(ctx context.Context, dial alertPeerDialer, peerID, method, path string, in, out any) error {
	var payload []byte
	if in != nil {
		var err error
		payload, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	var res *http.Response
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		dialed := false
		hc := &http.Client{Transport: &http.Transport{
			DisableKeepAlives: true,
			DialTLSContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
				conn, derr := dial(dctx, peerID)
				if derr == nil {
					dialed = true
				}
				return conn, derr
			},
		}}
		req, rerr := http.NewRequestWithContext(netgw.WithFeature(ctx, netgw.Feature(path)), method, "https://covey.peer"+path, body)
		if rerr != nil {
			return rerr
		}
		req.Header.Set("X-Covey-Version", "1")
		if peerEndpoint != "" {
			req.Header.Set(server.EndpointHeader, peerEndpoint)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err = hc.Do(req)
		if err == nil {
			break
		}
		if dialed || attempt == 1 || ctx.Err() != nil {
			return fmt.Errorf("cannot reach the device: %w", err)
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 2*time.Second {
			return fmt.Errorf("cannot reach the device: %w", err)
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("cannot reach the device: %w", err)
		case <-timer.C:
		}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		var pe protocol.Error
		_ = json.Unmarshal(raw, &pe)
		if res.StatusCode == http.StatusNotFound && pe.Code == "" {
			pe.Code = "agents_unavailable"
		}
		return &peerAPIError{Status: res.StatusCode, Code: pe.Code, Message: pe.Message}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// explicitRouteFlag reports whether a route flag was given on the command line.
func explicitRouteFlag(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) { found = found || f.Name == name })
	return found
}

// runningAgentStatus reads the running agent's status (agent-status.json, or the Android
// direct-link agent's file).
func runningAgentStatus(state string) (agentStatus, bool) {
	for _, name := range []string{"agent-status.json", "agent-direct-status.json"} {
		raw, err := os.ReadFile(filepath.Join(state, name))
		if err != nil {
			continue
		}
		var st agentStatus
		if json.Unmarshal(raw, &st) == nil && st.Running && st.Interface != "" {
			return st, true
		}
	}
	return agentStatus{}, false
}

// agentLANContext is the interface and address/prefix the running agent listens on, empty when
// no agent is running.
func agentLANContext(state string) (string, string) {
	st, ok := runningAgentStatus(state)
	if !ok {
		return "", ""
	}
	// The status has the network (10.0.0.0/24); --lan-cidr wants this device's address in it.
	prefix, perr := netip.ParsePrefix(st.CIDR)
	host, _, herr := net.SplitHostPort(st.Endpoint)
	addr, aerr := netip.ParseAddr(host)
	if perr == nil && herr == nil && aerr == nil && prefix.Contains(addr) {
		return st.Interface, netip.PrefixFrom(addr, prefix.Bits()).String()
	}
	return "", ""
}

// agentEndpoint is the address:port the running agent accepts connections on.
func agentEndpoint(state string) string {
	if st, ok := runningAgentStatus(state); ok {
		return st.Endpoint
	}
	return ""
}

// peerProjectRequest leaves the verified paired connection open for a tar stream.
func peerProjectRequest(ctx context.Context, dial alertPeerDialer, peer, method, path string, body io.Reader) (*http.Response, error) {
	hc := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial(ctx, peer)
		},
	}}
	req, err := http.NewRequestWithContext(netgw.WithFeature(ctx, "files"), method, "https://covey.peer"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Covey-Version", "1")
	req.Header.Set("Content-Type", "application/octet-stream")
	return hc.Do(req)
}

type alertPeerDialer func(ctx context.Context, peerID string) (net.Conn, error)

// newAlertDialer opens an mTLS stream to a paired device over its best route.
func newAlertDialer(s *storage.Store, id *auth.Identity, stateDir string, route func() (string, string)) alertPeerDialer {
	return newPeerDialer(s, id, stateDir, route, "", "")
}

// newPeerDialer is newAlertDialer with an optional fixed transport and endpoint (CLI flags).
func newPeerDialer(s *storage.Store, id *auth.Identity, stateDir string, route func() (string, string), transportID, endpoint string) alertPeerDialer {
	routed := newRoutedPeerDialer(s, id, stateDir, route, transportID, endpoint)
	return func(ctx context.Context, peerID string) (net.Conn, error) {
		conn, _, err := routed(ctx, peerID)
		return conn, err
	}
}

// routedPeerDialer also returns the endpoint the stream won (relay.EndpointHost for the relay).
type routedPeerDialer func(ctx context.Context, peerID string) (net.Conn, string, error)

func newRoutedPeerDialer(s *storage.Store, id *auth.Identity, stateDir string, route func() (string, string), transportID, endpoint string) routedPeerDialer {
	return func(ctx context.Context, peerID string) (net.Conn, string, error) {
		iface, cidr := route()
		return dialAgentStream(ctx, mtlsPeerDial, s, id, peerID, stateDir, iface, cidr, "", "auto", "auto", false, transportID, endpoint)
	}
}

// peerEndpoint is this device's running agent endpoint, sent with status and subscription
// requests so the other device can deliver alerts here directly.
var peerEndpoint string

func outputOr(err error, v any) error {
	if err != nil {
		return err
	}
	return output(v)
}
