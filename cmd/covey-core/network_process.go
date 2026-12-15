// Provides the local process network policy CLI and starts managed commands with their scope.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	netprocess "covey/internal/netgw/process"
)

func networkProcessCommand(state string, args []string) error {
	if len(args) == 0 {
		return errors.New("network-process status | config [-] | run -- PROGRAM [ARGS]")
	}
	switch args[0] {
	case "status":
		policy, err := netprocess.LoadProcessPolicy(state)
		if err != nil {
			return err
		}
		sessions := []map[string]string{}
		if runtime.GOOS == "linux" {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			sessions = linuxManagedScopes(ctx)
		}
		var vpn any
		if b, err := os.ReadFile(filepath.Join(state, "network-vpn-status.json")); err == nil {
			_ = json.Unmarshal(b, &vpn)
		}
		return output(map[string]any{
			"policy":          policy,
			"sessions":        sessions,
			"proxy_available": netprocess.ProcessProxyAddress(state) != "",
			"proxy_blocked":   netprocess.ProxyBlockedCount(state),
			"proxy_flows":     netprocess.ReadGatewayFlows(netprocess.ProxyFlowsPath(state), 30*time.Second),
			"vpn":             vpn,
		})
	case "config":
		if len(args) == 2 && args[1] == "-" {
			var policy netprocess.ProcessPolicy
			dec := json.NewDecoder(io.LimitReader(os.Stdin, 16<<10))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&policy); err != nil {
				return err
			}
			if err := netprocess.SaveProcessPolicy(state, policy); err != nil {
				return err
			}
		} else if len(args) != 1 {
			return errors.New("network-process config [-]")
		}
		policy, err := netprocess.LoadProcessPolicy(state)
		if err != nil {
			return err
		}
		return output(policy)
	case "run":
		if len(args) < 3 || args[1] != "--" {
			return errors.New("network-process run -- PROGRAM [ARGS]")
		}
		program, err := exec.LookPath(args[2])
		if err != nil {
			return err
		}
		path, argv, err := netprocess.ProcessCommand(state, program, args[3:])
		if err != nil {
			return err
		}
		return syscall.Exec(path, append([]string{path}, argv...), netprocess.SetProcessProxyEnv(os.Environ(), netprocess.ProcessProxyAddress(state)))
	case "root":
		if len(args) != 3 || (args[2] != "on" && args[2] != "off") {
			return errors.New("network-process root UID on|off")
		}
		uid, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := netprocess.ApplyAndroidRoot(ctx, state, uid, args[2] == "on"); err != nil {
			return err
		}
		return output(map[string]bool{"ok": true})
	case "enter":
		if len(args) < 4 || args[2] != "--" {
			return errors.New("missing network scope or command")
		}
		return netprocess.EnterProcess(state, args[1], args[3:])
	default:
		return errors.New("network-process status | config [-] | run -- PROGRAM [ARGS]")
	}
}

func linuxManagedScopes(ctx context.Context) []map[string]string {
	sessions := []map[string]string{}
	data, err := exec.CommandContext(ctx, "systemctl", "--user", "list-units", "--type=scope", "--plain", "--no-legend", "covey-net-*.scope").Output()
	if err != nil {
		return sessions
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", fields[0], "-p", "Id,IPIngressBytes,IPEgressBytes").Output()
		if err == nil {
			sessions = append(sessions, parseProperties(string(out)))
		}
	}
	return sessions
}

func parseProperties(raw string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		if key, value, ok := strings.Cut(line, "="); ok && value != "[not set]" && value != "[no data]" && value != "18446744073709551615" {
			out[key] = value
		}
	}
	return out
}
