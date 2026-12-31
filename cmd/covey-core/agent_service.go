// The agent's systemd user service: its state, and starting it when the app opens.
package main

import (
	"context"
	"covey/internal/agentunit"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// agentUnit is the Linux user service that runs `covey-core agent`.
const agentUnit = agentunit.Name

// runSystemctl invokes systemctl/loginctl; overridden in unit tests so tests never touch the host service.
var runSystemctl = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func unitActive() bool {
	return exec.Command("systemctl", "--user", "is-active", "--quiet", agentUnit).Run() == nil
}

// agentServiceCommand: agent-service status|ensure|restart|start|stop. The daemon (the user
// service) is the part of Covey that serves other devices; the app and tray are only windows
// onto it. "ensure" starts the service when it is installed but not running, so opening the
// app never has to be what makes this computer reachable.
func agentServiceCommand(args []string) error {
	if runtime.GOOS != "linux" {
		return output(map[string]any{"supported": false})
	}
	action := "status"
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "status", "ensure", "restart", "start", "stop":
	default:
		return errors.New("agent-service status|ensure|restart|start|stop")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".config")
	}
	_, statErr := os.Stat(filepath.Join(cfg, "systemd", "user", agentUnit))
	res := map[string]any{"supported": true, "installed": statErr == nil}
	if statErr != nil {
		if action == "restart" || action == "start" || action == "stop" {
			res["error"] = agentUnit + " is not installed"
		}
		return output(res)
	}
	active := func() bool {
		_, err := runSystemctl(ctx, "systemctl", "--user", "is-active", "--quiet", agentUnit)
		return err == nil
	}
	res["running"] = active()
	if out, err := runSystemctl(ctx, "systemctl", "--user", "is-enabled", agentUnit); err == nil {
		res["enabled"] = strings.TrimSpace(string(out)) == "enabled"
	} else {
		res["enabled"] = false
	}
	if out, err := runSystemctl(ctx, "loginctl", "show-user", "--property=Linger", "--value", strconv.Itoa(os.Getuid())); err == nil {
		// Without lingering the service stops when the user logs out.
		res["linger"] = strings.TrimSpace(string(out)) == "yes"
	}
	switch action {
	case "ensure":
		if res["running"] == false {
			if out, err := runSystemctl(ctx, "systemctl", "--user", "start", agentUnit); err != nil {
				res["error"] = firstNonEmptyErr(out, err)
			}
			res["running"] = active()
			res["started"] = res["running"] == true
		}
	case "start":
		_, _ = runSystemctl(ctx, "systemctl", "--user", "reset-failed", agentUnit)
		if out, err := runSystemctl(ctx, "systemctl", "--user", "start", agentUnit); err != nil {
			res["error"] = firstNonEmptyErr(out, err)
		}
		res["running"] = active()
		res["started"] = res["running"] == true
	case "stop":
		if out, err := runSystemctl(ctx, "systemctl", "--user", "stop", agentUnit); err != nil {
			res["error"] = firstNonEmptyErr(out, err)
		}
		res["running"] = active()
		res["stopped"] = res["running"] == false
	case "restart":
		_, _ = runSystemctl(ctx, "systemctl", "--user", "reset-failed", agentUnit)
		if out, err := runSystemctl(ctx, "systemctl", "--user", "restart", agentUnit); err != nil {
			res["error"] = firstNonEmptyErr(out, err)
		}
		res["running"] = active()
		res["restarted"] = res["running"] == true && res["error"] == nil
	}
	return output(res)
}

func firstNonEmptyErr(out []byte, err error) string {
	if s := strings.TrimSpace(string(out)); s != "" {
		return s
	}
	return err.Error()
}
