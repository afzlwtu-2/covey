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

func unitActive() bool {
	return exec.Command("systemctl", "--user", "is-active", "--quiet", agentUnit).Run() == nil
}

// agentServiceCommand: agent-service status|ensure. The daemon (the user service) is the
// part of Covey that serves other devices; the app and tray are only windows onto it. "ensure"
// starts the service when it is installed but not running, so opening the app never has to be
// what makes this computer reachable.
func agentServiceCommand(args []string) error {
	if runtime.GOOS != "linux" {
		return output(map[string]any{"supported": false})
	}
	action := "status"
	if len(args) > 0 {
		action = args[0]
	}
	if action != "status" && action != "ensure" {
		return errors.New("agent-service status|ensure")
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
		return output(res)
	}
	active := func() bool {
		return exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", agentUnit).Run() == nil
	}
	res["running"] = active()
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "is-enabled", agentUnit).Output(); err == nil {
		res["enabled"] = strings.TrimSpace(string(out)) == "enabled"
	} else {
		res["enabled"] = false
	}
	if out, err := exec.CommandContext(ctx, "loginctl", "show-user", "--property=Linger", "--value", strconv.Itoa(os.Getuid())).Output(); err == nil {
		// Without lingering the service stops when the user logs out.
		res["linger"] = strings.TrimSpace(string(out)) == "yes"
	}
	if action == "ensure" && res["running"] == false {
		if err := exec.CommandContext(ctx, "systemctl", "--user", "start", agentUnit).Run(); err != nil {
			res["error"] = err.Error()
		}
		res["running"] = active()
		res["started"] = res["running"] == true
	}
	return output(res)
}
