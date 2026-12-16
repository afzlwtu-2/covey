// Tests for `covey-core server`: the relay and push-gateway units it writes and the hold-only role set without a running agent.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/agentchat"
)

func TestRelayUnitRunsCoveyCoreWithTheRustRelaysFlags(t *testing.T) {
	fleet := strings.Repeat("ab", 32)
	u := relayUnit("/home/u/.local/bin/covey-core", "dxb", []string{fleet}, "127.0.0.1:4317", "/home/u/.local/state/covey-relay", true, "/home/u/.config/covey-relay/push-client.json")
	for _, want := range []string{
		"ExecStart=/home/u/.local/bin/covey-core relay-serve --name dxb --fleet " + fleet + " --listen 127.0.0.1:4317 --state /home/u/.local/state/covey-relay --push-gateway 127.0.0.1:4318 --push-client /home/u/.config/covey-relay/push-client.json",
		"After=network-online.target covey-push-gateway.service",
		"Restart=always",
	} {
		if !strings.Contains(u, want) {
			t.Fatalf("relay unit lacks %q:\n%s", want, u)
		}
	}
	if u := relayUnit("/opt/my covey/covey-core", "sin", []string{fleet}, "0.0.0.0:4317", "/s", false, ""); !strings.Contains(u, `ExecStart="/opt/my covey/covey-core" relay-serve`) || strings.Contains(u, "push") {
		t.Fatalf("quoting or push without a gateway:\n%s", u)
	}
	if g := pushGatewayUnit("/b/covey-core", "/k/fcm-sa.json"); !strings.Contains(g, "ExecStart=/b/covey-core push-gateway --listen 127.0.0.1:4318 --key /k/fcm-sa.json") {
		t.Fatal(g)
	}
}

func TestServerRoleWithoutARunningAgent(t *testing.T) {
	state := t.TempDir()
	_ = os.MkdirAll(filepath.Join(state, "agentchat"), 0o700)
	_ = os.WriteFile(settingsPath(state), []byte(`{"interaction":"attended"}`), 0o600)
	if err := setAgentRole(state, agentchat.RoleCloud); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(settingsPath(state))
	if role, _ := agentRole(state); role != agentchat.RoleCloud || !strings.Contains(string(b), `"interaction": "attended"`) {
		t.Fatalf("role not set or other settings lost: %s", b)
	}
	if st := serverState(state); st.Role != "server" {
		t.Fatalf("status %+v", st)
	}
	if err := setAgentRole(state, ""); err != nil {
		t.Fatal(err)
	}
	if role, _ := agentRole(state); role != "" {
		t.Fatalf("role %q after off", role)
	}
}

func TestWriteUserUnitKeepsTheOldUnit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := writeUserUnit(relayUnitName, "old"); err != nil {
		t.Fatal(err)
	}
	if err := writeUserUnit(relayUnitName, "new"); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(userUnitPath(relayUnitName) + ".pre-covey-core-*")
	if b, _ := os.ReadFile(userUnitPath(relayUnitName)); string(b) != "new" || len(matches) != 1 {
		t.Fatalf("unit %q, backups %v", b, matches)
	}
}
