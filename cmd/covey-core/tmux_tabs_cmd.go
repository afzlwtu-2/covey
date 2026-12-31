//go:build !slim || agents || mcp

package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/tmuxtabs"
)

// `covey tmux-tabs refresh [SESSION]` runs from the Termux ~/.tmux.conf status-right every few
// seconds, so it is dispatched here, before main() and its state setup, to stay cheap. The
// $PREFIX/bin/covey wrapper (and the laptop's ~/.local/bin/covey) passes `--state DIR` first.
// Tab labels use the titles of Covey's terminal sessions, read from the agent's chat socket.
func init() {
	args := os.Args[1:]
	state := ""
	if len(args) >= 2 && args[0] == "--state" {
		state, args = args[1], args[2:]
	} else if len(args) >= 1 && strings.HasPrefix(args[0], "--state=") {
		state, args = strings.TrimPrefix(args[0], "--state="), args[1:]
	}
	if len(args) == 0 || args[0] != "tmux-tabs" {
		return
	}
	if state != "" {
		tmuxtabs.Sessions = func() ([]tmuxtabs.Session, error) { return tmuxSessions(state) }
	}
	fmt.Println(tmuxtabs.Main(args[1:]))
	os.Exit(0)
}

// tmuxSessions lists Covey's terminal sessions for the tab labels, briefly: the bar refreshes
// every few seconds and must not wait on a busy agent.
func tmuxSessions(state string) ([]tmuxtabs.Session, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	var list struct{ Sessions []agentchat.CLISession }
	if err := (&mcpEnv{state: state}).chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/cli", nil, &list); err != nil {
		return nil, err
	}
	out := make([]tmuxtabs.Session, 0, len(list.Sessions))
	for _, s := range list.Sessions {
		out = append(out, tmuxtabs.Session{PID: s.PID, Title: s.Title})
	}
	return out, nil
}
