//go:build !slim || agents || mcp

// `covey agents`: follows a paired device's alerts (on, paused, off) and removes the terminal agent hooks older Covey versions installed; chat alerts are answered through the agents answer API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"covey/internal/agentwatch"
	"covey/internal/storage"
)

const agentsUsage = `agents                         on a terminal: every chat, opened on Covey's own chat screen (covey ai)
agents --json                  the devices this one gets agent alerts from
agents status PEER             that device's coding agents (working, waiting, done) and this subscription
agents subscribe PEER on|paused|off
agents answer PEER -           read {"agent":KEY,"option":"1"|"text":"…"|"key":"escape"} from stdin`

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
