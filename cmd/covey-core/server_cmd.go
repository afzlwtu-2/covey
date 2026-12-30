// `covey-core server`: makes a headless Linux install a Server Agent (a full Covey agent without a UI, run by covey-agent.service, with 5-hour warm-ups off until chosen per account) that can be paired and optionally relays for the owner's devices with `relay-serve` and the push gateway as systemd user services.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/bootstrap"
	"covey/internal/relayserver"
	"covey/internal/storage"
)

const (
	relayUnitName       = "covey-relay.service"
	pushGatewayUnitName = "covey-push-gateway.service"
	pushGatewayListen   = "127.0.0.1:4318"
	// serverAgentPort is the agent's port when `server setup` writes covey-agent.service, the
	// same as an install over SSH.
	serverAgentPort = 8731
)

type serverStatus struct {
	// Role is "server agent" or "device".
	Role string `json:"role"`
	// Agent is covey-agent.service's state; Warmups says how 5-hour warm-ups default.
	Agent       string   `json:"agent"`
	Warmups     string   `json:"warmups"`
	Relay       string   `json:"relay"`
	PushGateway string   `json:"push_gateway"`
	Steps       []string `json:"steps,omitempty"`
}

func serverCmd(state string, s *storage.Store, args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "status":
		return output(serverState(state))
	case "setup":
		return serverSetup(state, s, args[1:])
	case "off":
		// Back to an ordinary device: account warm-ups default on again. The agent service
		// and a relay keep running (`server relay off` stops the relay).
		if err := setAgentRole(state, ""); err != nil {
			return err
		}
		st := serverState(state)
		st.Steps = []string{"An ordinary device again: 5-hour warm-ups default on for each account"}
		return output(st)
	case "relay":
		if len(args) == 2 && args[1] == "off" {
			var steps []string
			for _, u := range []string{relayUnitName, pushGatewayUnitName} {
				if unitInstalled(u) {
					if out, err := systemctlUser("disable", "--now", u); err != nil {
						return fmt.Errorf("stop %s: %v (%s)", u, err, out)
					}
					steps = append(steps, "Stopped "+u)
				}
			}
			st := serverState(state)
			st.Steps = steps
			return output(st)
		}
	}
	return errors.New("usage: covey-core --state DIR server status | setup [--relay NAME [--fleet OWNER_ID] [--listen 127.0.0.1:4317] [--relay-state DIR] [--push-key FCM_SERVICE_ACCOUNT.json --push-client FIREBASE_CLIENT.json]] [--no-start] | off | relay off")
}

func serverState(state string) serverStatus {
	st := serverStatus{Role: "device", Agent: unitState(bootstrap.AgentUnit), Warmups: "on by default for each account",
		Relay: unitState(relayUnitName), PushGateway: unitState(pushGatewayUnitName)}
	if role, _ := agentRole(state); (agentchat.Settings{Role: role}).ServerAgent() {
		st.Role = "server agent"
		st.Warmups = "off until turned on for an account"
	}
	return st
}

func serverSetup(state string, s *storage.Store, args []string) error {
	fs := flag.NewFlagSet("server setup", flag.ContinueOnError)
	relayName := fs.String("relay", "", "also relay for the owner's devices under this name (for example dxb)")
	var fleets stringFlags
	fs.Var(&fleets, "fleet", "owner device ID whose devices may use the relay (default: the relay owner this device joined)")
	listen := fs.String("listen", "127.0.0.1:4317", "relay address: loopback behind a reverse proxy, or 0.0.0.0:PORT for a plain public port")
	home, _ := os.UserHomeDir()
	relayState := fs.String("relay-state", filepath.Join(home, ".local", "state", "covey-relay"), "relay state folder (signed policies, push tokens)")
	pushKey := fs.String("push-key", filepath.Join(home, ".config", "covey-relay", "fcm-sa.json"), "FCM service account for wakes (used when the file exists)")
	pushClient := fs.String("push-client", filepath.Join(home, ".config", "covey-relay", "push-client.json"), "Firebase client options for devices (used when the file exists)")
	noStart := fs.Bool("no-start", false, "write the services without starting them")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Check the relay's owner before changing anything.
	if *relayName != "" {
		if len(fleets) == 0 && s != nil {
			if cfg, err := s.RelaySettings(context.Background()); err == nil && relayserver.IsDeviceID(cfg.Fleet) {
				fleets = append(fleets, cfg.Fleet)
			}
		}
		if len(fleets) == 0 {
			return errors.New("name the relay's owner with --fleet OWNER_DEVICE_ID (the device ID of the owner's laptop)")
		}
		for _, f := range fleets {
			if !relayserver.IsDeviceID(f) {
				return fmt.Errorf("--fleet %q is not a device ID", f)
			}
		}
	}
	if abs, err := filepath.Abs(state); err == nil {
		state = abs
	}
	var steps []string
	bare := false
	if role, _ := agentRole(state); s != nil && !(agentchat.Settings{Role: role}).ServerAgent() {
		// A new server only connects (and relays when asked). A server or paired device from
		// before keeps its services.
		var err error
		if bare, err = s.StartBareServer(); err != nil {
			return err
		}
	}
	if err := setAgentRole(state, agentchat.RoleServer); err != nil {
		return err
	}
	if bare {
		touchAgentWake(state, agentWakeModules)
		steps = append(steps, "Server Agent: connections only; services are added when your devices' add-ons need them")
	} else {
		steps = append(steps, "Server Agent: keeps the services it has; add-ons on your devices add what they need")
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if b, err := filepath.EvalSymlinks(bin); err == nil {
		bin = b
	}
	// The agent itself: an install over SSH has already written covey-agent.service (kept as
	// it is unless a relay is asked for); a server set up by hand or by
	// scripts/deploy_covey_server.sh gets the same unit.
	var relay *embeddedRelay
	push := false
	if *relayName != "" {
		push = fileExists(*pushKey) && fileExists(*pushClient)
		relay = &embeddedRelay{name: *relayName, fleets: fleets, listen: *listen, state: *relayState}
		if push {
			if _, err := relayserver.LoadPushClient(*pushClient); err != nil {
				return fmt.Errorf("--push-client %s: %w", *pushClient, err)
			}
			relay.pushGateway, relay.pushClient = pushGatewayListen, *pushClient
			if err := writeUserUnit(pushGatewayUnitName, pushGatewayUnit(bin, *pushKey)); err != nil {
				return err
			}
			steps = append(steps, "Push gateway for waking dozing phones ("+pushGatewayUnitName+")")
		}
	}
	if relay != nil || !unitInstalled(bootstrap.AgentUnit) {
		if relay != nil && unitInstalled(relayUnitName) && !*noStart {
			// The relay moves into the agent: stop the separate service first (same port) and
			// keep its unit beside as covey-relay.service.pre-embedded-<UTC> for a rollback.
			if out, err := systemctlUser("disable", "--now", relayUnitName); err != nil {
				return fmt.Errorf("stop %s: %v (%s)", relayUnitName, err, out)
			}
			backup := userUnitPath(relayUnitName) + ".pre-embedded-" + time.Now().UTC().Format("20060102T150405Z")
			if err := os.Rename(userUnitPath(relayUnitName), backup); err != nil {
				return err
			}
			steps = append(steps, "Stopped the separate relay service (kept as "+filepath.Base(backup)+")")
		}
		if err := writeUserUnit(bootstrap.AgentUnit, serverAgentUnit(bin, state, relay)); err != nil {
			return err
		}
		steps = append(steps, "Agent service "+bootstrap.AgentUnit+" on port "+fmt.Sprint(serverAgentPort))
		if relay != nil {
			steps = append(steps, fmt.Sprintf("Relay %s on %s inside the agent", relay.name, relay.listen))
		}
		if !*noStart {
			if out, err := systemctlUser("daemon-reload"); err != nil {
				return fmt.Errorf("systemctl --user daemon-reload: %v (%s)", err, out)
			}
			if push {
				if out, err := systemctlUser("enable", "--now", pushGatewayUnitName); err != nil {
					return fmt.Errorf("start %s: %v (%s)", pushGatewayUnitName, err, out)
				}
			}
			if out, err := systemctlUser("enable", bootstrap.AgentUnit); err != nil {
				return fmt.Errorf("enable %s: %v (%s)", bootstrap.AgentUnit, err, out)
			}
			if out, err := systemctlUser("restart", bootstrap.AgentUnit); err != nil {
				return fmt.Errorf("start %s: %v (%s)", bootstrap.AgentUnit, err, out)
			}
			steps = append(steps, "Started the agent; pair it from your laptop or phone")
		}
	}
	st := serverState(state)
	st.Steps = steps
	return output(st)
}

type stringFlags []string

func (l *stringFlags) String() string     { return strings.Join(*l, ",") }
func (l *stringFlags) Set(v string) error { *l = append(*l, v); return nil }

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func systemdQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'\\$%") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(s) + `"`
}

func relayUnit(bin, name string, fleets []string, listen, state string, push bool, pushClient string) string {
	args := []string{systemdQuote(bin), "relay-serve", "--name", systemdQuote(name)}
	for _, f := range fleets {
		args = append(args, "--fleet", f)
	}
	args = append(args, "--listen", systemdQuote(listen), "--state", systemdQuote(state))
	after := "network-online.target"
	wants := "network-online.target"
	if push {
		args = append(args, "--push-gateway", pushGatewayListen, "--push-client", systemdQuote(pushClient))
		after += " " + pushGatewayUnitName
		wants += " " + pushGatewayUnitName
	}
	return fmt.Sprintf(`[Unit]
Description=Covey relay (%s) in covey-core
After=%s
Wants=%s

[Service]
ExecStart=%s
Restart=always
RestartSec=2
NoNewPrivileges=yes
LimitNOFILE=65536

[Install]
WantedBy=default.target
`, name, after, wants, strings.Join(args, " "))
}

// serverAgentUnit is covey-agent.service for a Server Agent: the unit an install over SSH
// writes, on every interface and the system Tailscale address when there is one. With a relay
// the same process also serves it (relay_embed.go), so one service is the whole server.
func serverAgentUnit(bin, state string, relay *embeddedRelay) string {
	unit := bootstrap.SystemdUnit(systemdQuote(bin), systemdQuote(state), "auto", "auto", serverAgentPort, true)
	if relay == nil {
		return unit
	}
	args := []string{"--relay-name", systemdQuote(relay.name), "--relay-listen", systemdQuote(relay.listen)}
	for _, f := range relay.fleets {
		args = append(args, "--relay-fleet", f)
	}
	if relay.state != "" {
		args = append(args, "--relay-state", systemdQuote(relay.state))
	}
	if relay.pushGateway != "" && relay.pushClient != "" {
		args = append(args, "--relay-push-gateway", relay.pushGateway, "--relay-push-client", systemdQuote(relay.pushClient))
		unit = strings.Replace(unit, "After=network-online.target\n", "After=network-online.target "+pushGatewayUnitName+"\n", 1)
		unit = strings.Replace(unit, "Wants=network-online.target\n", "Wants=network-online.target "+pushGatewayUnitName+"\n", 1)
	}
	return strings.Replace(unit, "\nRestart=always", " "+strings.Join(args, " ")+"\nRestart=always", 1)
}

func pushGatewayUnit(bin, key string) string {
	return fmt.Sprintf(`[Unit]
Description=Covey push gateway (FCM wakes for the relay, loopback only)
After=network-online.target

[Service]
ExecStart=%s push-gateway --listen %s --key %s
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
`, systemdQuote(bin), pushGatewayListen, systemdQuote(key))
}

func userUnitPath(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", name)
}

func unitInstalled(name string) bool { return fileExists(userUnitPath(name)) }

// writeUserUnit installs a user unit, keeping a different earlier one (for example the Rust
// covey-relay's) beside it as NAME.pre-covey-core-<UTC> so it can be restored.
func writeUserUnit(name, content string) error {
	path := userUnitPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil && string(old) != content {
		backup := path + ".pre-covey-core-" + time.Now().UTC().Format("20060102T150405Z")
		if err := os.WriteFile(backup, old, 0o644); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func systemctlUser(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func unitState(name string) string {
	if !unitInstalled(name) {
		return "not set up"
	}
	out, _ := systemctlUser("is-active", name)
	if out == "" {
		return "unknown"
	}
	return out
}

func settingsPath(state string) string { return filepath.Join(state, "agentchat", "settings.json") }

func agentRole(state string) (string, error) {
	b, err := os.ReadFile(settingsPath(state))
	if err != nil {
		return "", err
	}
	var v struct {
		Role string `json:"role"`
	}
	err = json.Unmarshal(b, &v)
	return v.Role, err
}

// setAgentRole sets the agent-chat role through the running agent, or in its settings file
// when the agent is not running yet (a new install).
func setAgentRole(state, role string) error {
	c := newChatClient(state, 0)
	var cur map[string]any
	if err := c.call("", "GET", "/v1/chat/settings", nil, &cur); err == nil {
		if cur == nil {
			cur = map[string]any{}
		}
		if role == "" {
			delete(cur, "role")
		} else {
			cur["role"] = role
		}
		return c.call("", "POST", "/v1/chat/settings", cur, nil)
	}
	cur = map[string]any{}
	if b, err := os.ReadFile(settingsPath(state)); err == nil {
		if err := json.Unmarshal(b, &cur); err != nil {
			return fmt.Errorf("%s: %w", settingsPath(state), err)
		}
	}
	if role == "" {
		delete(cur, "role")
	} else {
		cur["role"] = role
	}
	b, _ := json.MarshalIndent(cur, "", "  ")
	if err := os.MkdirAll(filepath.Dir(settingsPath(state)), 0o700); err != nil {
		return err
	}
	tmp := settingsPath(state) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, settingsPath(state))
}
