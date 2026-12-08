// Wake markers: files the app and CLI touch so the agent reacts at once instead of polling often.
package main

import (
	"os"
	"path/filepath"
	"time"
)

const (
	// agentWakeUI is touched by the app while it shows live agent status.
	agentWakeUI = "ui"
	// agentWakeRelay is touched by CLI commands that change relay, pairing or access settings.
	agentWakeRelay = "relay"
	// agentWakePush is touched by the Android app when a push wake arrives.
	agentWakePush = "push"
)

const (
	statusFastInterval = 2 * time.Second
	statusSlowInterval = time.Minute
	// statusFastWindow keeps 2 s status updates going after the app last looked.
	statusFastWindow = 15 * time.Second
)

func statusInterval(fastUntil time.Time) time.Duration {
	if time.Now().Before(fastUntil) {
		return statusFastInterval
	}
	return statusSlowInterval
}

func agentWakeDir(state, name string) string {
	dir := filepath.Join(state, "wake", name)
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// touchAgentWake tells a running agent that something it watches changed.
func touchAgentWake(state, name string) {
	_ = os.WriteFile(filepath.Join(agentWakeDir(state, name), "changed"), []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600)
}

// relayAffectingCommands change what the relay listener or its signed policy depends on.
var relayAffectingCommands = map[string]bool{
	"relay": true, "approve": true, "revoke": true, "remove": true, "pair": true, "finish": true,
	"invite": true, "rename-peer": true, "network-policy": true, "acl": true, "access": true,
	"group": true, "peer-tags": true, "introduce": true, "relay-offer": true, "tailnet-pair": true,
	"init": true,
}
