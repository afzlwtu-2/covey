//go:build !slim || setup

// peer-maintain: upgrades a paired Linux device's agent, installs its desktop app or switches it to ghost mode (agent only) over the Covey Agent SSH stream, direct or relay, with no saved SSH login.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/storage"
)

type agentStreamDial func(ctx context.Context, peerID string) (net.Conn, string, error)

// peerMaintainCommand reads a bootstrap.MaintainRequest (JSON) from stdin. "access": ["all"]
// grants every access resource. After a core upgrade it waits until the agent runs the new build.
func peerMaintainCommand(state string, s *storage.Store, id *auth.Identity, peerArg string, stdin io.Reader, dial agentStreamDial) error {
	peer, err := s.Peer(peerArg)
	if err != nil || peer.Status != "paired" {
		return errors.New("paired device not found")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 65536))
	if err != nil {
		return err
	}
	var req bootstrap.MaintainRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return err
	}
	if len(req.Access) == 1 && req.Access[0] == "all" {
		req.Access = append([]string(nil), storage.AccessResources...)
	}
	req.Me = id.ID
	if req.Packages, err = setupPackages(state); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	conn, route, err := dial(ctx, peer.ID)
	if err != nil {
		return maintainDialError(peer.Name, err)
	}
	res, err := bootstrap.Maintain(ctx, conn, req)
	if err != nil {
		return err
	}
	out := map[string]any{"result": res, "route": route}
	if res.Restarting {
		out["restarted"] = waitForRestart(ctx, peer.ID, dial)
	}
	return output(out)
}

// waitForRestart reconnects for up to a minute until the agent runs the installed build.
func waitForRestart(ctx context.Context, peerID string, dial agentStreamDial) bool {
	deadline := time.Now().Add(time.Minute)
	time.Sleep(4 * time.Second)
	for time.Now().Before(deadline) {
		attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
		conn, _, err := dial(attempt, peerID)
		if err == nil {
			ok, _ := bootstrap.AgentRestarted(attempt, conn)
			_ = conn.Close()
			if ok {
				cancel()
				return true
			}
		}
		cancel()
		time.Sleep(3 * time.Second)
	}
	return false
}

func maintainDialError(name string, err error) error {
	if strings.Contains(err.Error(), "service_unavailable") {
		return fmt.Errorf("the Terminal service is off on %s: turn it on in its add-ons first (for a server: Settings → Add-ons → %s)", name, name)
	}
	if strings.Contains(err.Error(), "ssh_approval_required") || strings.Contains(err.Error(), "403") {
		return fmt.Errorf("turn on Terminal and commands for this device on %s first (its Access page)", name)
	}
	return fmt.Errorf("reach %s: %w", name, err)
}
