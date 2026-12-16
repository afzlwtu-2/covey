// `covey-core server`: turns a headless (ghost) install into a Covey server that only holds seats (no agents, warm-ups or limit reads) and optionally relays for the owner's devices with `relay-serve` and the push gateway as systemd user services.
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
	"covey/internal/relayserver"
	"covey/internal/storage"
)

const (
	relayUnitName       = "covey-relay.service"
	pushGatewayUnitName = "covey-push-gateway.service"
	pushGatewayListen   = "127.0.0.1:4318"
)

type serverStatus struct {
	Role        string   `json:"role"`
	Holds       string   `json:"holds"`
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
		// Back to an ordinary device: agents, warm-ups and limit reads on again. A relay
		// keeps running until `server relay off`.
		if err := setAgentRole(state, ""); err != nil {
			return err
		}
		st := serverState(state)
		st.Steps = []string{"Agents, warm-ups and limit reads are on again"}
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
	st := serverStatus{Role: "device", Holds: "runs agents", Relay: unitState(relayUnitName), PushGateway: unitState(pushGatewayUnitName)}
	if role, _ := agentRole(state); role == agentchat.RoleCloud {
		st.Role = "server"
		st.Holds = "holds seats only: no agents, warm-ups or limit reads"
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
	var steps []string
	if err := setAgentRole(state, agentchat.RoleCloud); err != nil {
		return err
	}
	steps = append(steps, "Covey server: holds seats only, with no agents, warm-ups or limit reads")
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
		bin, err := os.Executable()
		if err != nil {
			return err
		}
		if b, err := filepath.EvalSymlinks(bin); err == nil {
			bin = b
		}
		push := fileExists(*pushKey) && fileExists(*pushClient)
		if push {
			if _, err := relayserver.LoadPushClient(*pushClient); err != nil {
				return fmt.Errorf("--push-client %s: %w", *pushClient, err)
			}
			if err := writeUserUnit(pushGatewayUnitName, pushGatewayUnit(bin, *pushKey)); err != nil {
				return err
			}
			steps = append(steps, "Push gateway for waking dozing phones ("+pushGatewayUnitName+")")
		}
		if err := writeUserUnit(relayUnitName, relayUnit(bin, *relayName, fleets, *listen, *relayState, push, *pushClient)); err != nil {
			return err
		}
		steps = append(steps, fmt.Sprintf("Relay %s on %s (%s)", *relayName, *listen, relayUnitName))
		if !*noStart {
			if out, err := systemctlUser("daemon-reload"); err != nil {
				return fmt.Errorf("systemctl --user daemon-reload: %v (%s)", err, out)
			}
			units := []string{relayUnitName}
			if push {
				units = []string{pushGatewayUnitName, relayUnitName}
			}
			for _, u := range units {
				if out, err := systemctlUser("enable", u); err != nil {
					return fmt.Errorf("enable %s: %v (%s)", u, err, out)
				}
				if out, err := systemctlUser("restart", u); err != nil {
					return fmt.Errorf("start %s: %v (%s)", u, err, out)
				}
			}
			steps = append(steps, "Started the relay")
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
