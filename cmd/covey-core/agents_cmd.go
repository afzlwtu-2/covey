// `covey agents`: follows a paired device's alerts (on, paused, off) and removes the terminal agent hooks older Covey versions installed; chat alerts are answered through the agents answer API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/netgw"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/protocol"
)

const agentsUsage = `agents                         on a terminal: every chat, opened on Covey's own chat screen (covey ai)
agents --json                  the devices this one gets agent alerts from
agents status PEER             that device's coding agents (working, waiting, done) and this subscription
agents subscribe PEER on|paused|off
agents answer PEER -           read {"agent":KEY,"option":"1"|"text":"…"|"key":"escape"} from stdin`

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

// peerEndpoint is this device's running agent endpoint, sent with status and subscription
// requests so the other device can deliver alerts here directly.
var peerEndpoint string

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

func agentsCommand(s *storage.Store, state string, a []string, stdin io.Reader, dial alertPeerDialer) error {
	if len(a) == 2 && a[1] == "--json" {
		a = a[:1] // on a terminal, plain `covey agents` opens the chat list instead
	}
	if len(a) == 1 {
		following := agentwatch.Following(state)
		list := []map[string]any{}
		for id, sub := range following {
			name := sub.Name
			if p, err := s.Peer(id); err == nil {
				name = p.Name
			}
			list = append(list, map[string]any{"peer": id, "name": name, "state": sub.State, "changed": sub.Changed})
		}
		sort.Slice(list, func(i, j int) bool { return fmt.Sprint(list[i]["name"]) < fmt.Sprint(list[j]["name"]) })
		// Devices this one started agent chats on lately: those chats list and alert here.
		started := []map[string]any{}
		for id, at := range agentwatch.Started(state) {
			started = append(started, map[string]any{"peer": id, "at": at})
		}
		sort.Slice(started, func(i, j int) bool { return fmt.Sprint(started[i]["peer"]) < fmt.Sprint(started[j]["peer"]) })
		return output(map[string]any{"following": list, "started": started})
	}
	if len(a) < 3 {
		return errors.New(agentsUsage)
	}
	peer, err := s.Peer(a[2])
	if err != nil || peer.Status != "paired" {
		if a[1] == "subscribe" && len(a) == 4 && a[3] == agentwatch.Off {
			// Forget a subscription to a device that is gone.
			_, err := agentwatch.SetFollowing(state, a[2], "", agentwatch.Off)
			if err != nil {
				return err
			}
			return output(map[string]string{"subscription": agentwatch.Off})
		}
		return errors.New("paired device not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	peerEndpoint = agentEndpoint(state)
	switch a[1] {
	case "status":
		var res map[string]any
		if err := peerJSON(ctx, dial, peer.ID, http.MethodGet, agentwatch.ListPath, nil, &res); err != nil {
			return err
		}
		// The other device's record is the truth (it may have been reset or upgraded).
		if remote, _ := res["subscription"].(string); remote != "" && remote != agentwatch.FollowState(state, peer.ID) {
			_, _ = agentwatch.SetFollowing(state, peer.ID, peer.Name, remote)
		}
		res["peer"], res["name"] = peer.ID, peer.Name
		return output(res)
	case "subscribe":
		if len(a) != 4 {
			return errors.New(agentsUsage)
		}
		want := a[3]
		if want != agentwatch.On && want != agentwatch.Paused && want != agentwatch.Off {
			return agentwatch.ErrState
		}
		before := agentwatch.FollowState(state, peer.ID)
		// Record it here first so alerts that race the reply are accepted (or refused).
		if _, err := agentwatch.SetFollowing(state, peer.ID, peer.Name, want); err != nil {
			return err
		}
		var res map[string]any
		err := peerJSON(ctx, dial, peer.ID, http.MethodPost, agentwatch.SubscriptionPath, map[string]string{"state": want}, &res)
		if err != nil {
			if want != agentwatch.Off {
				_, _ = agentwatch.SetFollowing(state, peer.ID, peer.Name, before)
				return err
			}
			// Unsubscribing works locally too: this device now refuses that device's alerts.
			return output(map[string]any{"subscription": agentwatch.Off, "remote": err.Error()})
		}
		return output(res)
	case "answer":
		if len(a) != 4 || a[3] != "-" {
			return errors.New(agentsUsage)
		}
		var ans agentwatch.Answer
		if err := json.NewDecoder(io.LimitReader(stdin, 8192)).Decode(&ans); err != nil {
			return fmt.Errorf("answer: %w", err)
		}
		ans.Text = strings.TrimSpace(ans.Text)
		var res map[string]any
		if err := peerJSON(ctx, dial, peer.ID, http.MethodPost, agentwatch.AnswerPath, ans, &res); err != nil {
			return err
		}
		return output(res)
	}
	return errors.New(agentsUsage)
}

// removeAlertHooks takes the retired terminal agent-alert hooks out of Claude Code's and
// Codex's settings at agent start (Claude's prompt hook that names tmux tabs stays).
func removeAlertHooks() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	if changed, err := agentwatch.RemoveAlertHooks(home); len(changed) > 0 || err != nil {
		msg, _ := json.Marshal(map[string]any{"alert_hooks_removed": changed, "error": errString(err)})
		fmt.Fprintln(os.Stderr, string(msg))
	}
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
