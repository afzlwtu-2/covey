// Tests for `covey-core server`: the agent, relay and push-gateway units it writes and the Server Agent role set without a running agent, including settings from older installs.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"covey/internal/agentchat"
	"covey/internal/bootstrap"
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
	if err := setAgentRole(state, agentchat.RoleServer); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(settingsPath(state))
	if role, _ := agentRole(state); role != agentchat.RoleServer || !strings.Contains(string(b), `"interaction": "attended"`) {
		t.Fatalf("role not set or other settings lost: %s", b)
	}
	if st := serverState(state); st.Role != "server agent" || !strings.Contains(st.Warmups, "off") {
		t.Fatalf("status %+v", st)
	}
	// An install from before the Server Agent stored role "cloud"; "server" is read alike.
	for _, old := range []string{`{"role":"cloud"}`, `{"role":"server"}`} {
		_ = os.WriteFile(settingsPath(state), []byte(old), 0o600)
		if st := serverState(state); st.Role != "server agent" {
			t.Fatalf("%s: status %+v", old, st)
		}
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

func TestServerAgentUnitRunsTheFullAgent(t *testing.T) {
	u := serverAgentUnit("/home/u/.local/bin/covey-core", "/home/u/.local/share/covey", nil)
	for _, want := range []string{
		"ExecStart=/home/u/.local/bin/covey-core agent --state /home/u/.local/share/covey --interface auto --lan-cidr auto --port 8731 --system-tailnet",
		"Restart=always",
		"WantedBy=default.target",
	} {
		if !strings.Contains(u, want) {
			t.Fatalf("agent unit lacks %q:\n%s", want, u)
		}
	}
}

func TestServerSetupWritesTheAgentUnitOnlyWhenMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state := t.TempDir()
	if err := serverSetup(state, nil, []string{"--no-start"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(userUnitPath(bootstrap.AgentUnit))
	if err != nil || !strings.Contains(string(b), " agent --state ") {
		t.Fatalf("agent unit: %s %v", b, err)
	}
	if role, _ := agentRole(state); role != agentchat.RoleServer {
		t.Fatalf("role %q", role)
	}
	// An install over SSH wrote its own unit first: setup keeps it.
	if err := os.WriteFile(userUnitPath(bootstrap.AgentUnit), []byte("ssh install"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := serverSetup(state, nil, []string{"--no-start"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(userUnitPath(bootstrap.AgentUnit)); string(b) != "ssh install" {
		t.Fatalf("the install's agent unit was replaced: %s", b)
	}
}

func TestServerAgentUnitCarriesTheRelayInsideTheAgent(t *testing.T) {
	fleet := strings.Repeat("a", 64)
	r := &embeddedRelay{name: "dxb", fleets: []string{fleet}, listen: "127.0.0.1:4317", state: "/home/u/.local/state/covey-relay",
		pushGateway: pushGatewayListen, pushClient: "/home/u/.config/covey-relay/push-client.json"}
	u := serverAgentUnit("/home/u/.local/bin/covey-core", "/home/u/.local/share/covey", r)
	for _, want := range []string{
		"--system-tailnet --relay-name dxb --relay-listen 127.0.0.1:4317 --relay-fleet " + fleet,
		"--relay-state /home/u/.local/state/covey-relay --relay-push-gateway 127.0.0.1:4318 --relay-push-client /home/u/.config/covey-relay/push-client.json\n",
		"After=network-online.target covey-push-gateway.service",
		"Restart=always",
	} {
		if !strings.Contains(u, want) {
			t.Fatalf("agent unit lacks %q:\n%s", want, u)
		}
	}
	if strings.Count(u, "ExecStart=") != 1 || strings.Contains(u, "relay-serve") {
		t.Fatalf("the relay must run inside the agent:\n%s", u)
	}
	if got := r.relayArgs(); !strings.Contains(strings.Join(got, " "), "--name dxb --listen 127.0.0.1:4317 --fleet "+fleet) {
		t.Fatalf("relay args %v", got)
	}
}

func TestServerSetupStartsBareOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, state := moduleStore(t)
	setup := func() []string {
		t.Helper()
		if err := serverSetup(state, s, []string{"--no-start"}); err != nil {
			t.Fatal(err)
		}
		inv, err := s.Modules()
		if err != nil {
			t.Fatal(err)
		}
		return inv.Enabled
	}
	if on := setup(); len(on) != 0 {
		t.Fatalf("a new server starts with %v", on)
	}
	if _, err := s.ChangeModules([]string{"terminal"}, true, false, 0); err != nil {
		t.Fatal(err)
	}
	if on := setup(); len(on) != 1 {
		t.Fatalf("running setup again (a deploy) changed the services: %v", on)
	}
	// A server from before add-ons has the role and no list, even when nothing is paired.
	old, oldState := moduleStore(t)
	if err := setAgentRole(oldState, agentchat.RoleServer); err != nil {
		t.Fatal(err)
	}
	if err := serverSetup(oldState, old, []string{"--no-start"}); err != nil {
		t.Fatal(err)
	}
	if !old.ModuleEnabled("vaults") || !old.ModuleEnabled("agents.host") {
		t.Fatal("an existing server lost services on an update")
	}
}
