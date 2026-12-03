package main

import (
	"context"
	"errors"
	"flag"
	"runtime"
	"time"

	"covey/internal/firewall"
	"covey/internal/storage"
)

const firewallPref = "firewall-opened-v1"

// firewallCommand: firewall status | open | close [--port N] [--prompt].
//
//	status  which firewalls look active and whether Covey has opened its port here
//	open    allow the agent port from every address on every interface
//	close   take that rule away again
//
// Opening needs root. It tries root itself, then `sudo -n`; --prompt also lets the desktop's
// password dialog (pkexec) ask. Without any of them it says so and prints the command to run.
func firewallCommand(s *storage.Store, args []string) error {
	fs := flag.NewFlagSet("firewall", flag.ContinueOnError)
	port := fs.Int("port", firewall.DefaultPort, "agent TCP port")
	prompt := fs.Bool("prompt", false, "ask for the administrator password with pkexec when needed")
	action := "status"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		action, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return output(map[string]any{"supported": false})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	active := firewall.Active(ctx)
	switch action {
	case "status":
		opened, _, _ := s.Preference(firewallPref)
		return output(map[string]any{
			"supported": true, "active": active, "opened": opened == "true",
			"needed": blocksByDefault(active) && opened != "true", "port": *port,
			"command": firewall.ManualCommand(active, *port),
		})
	case "open", "close":
		res := firewall.Run(ctx, action, *port, *prompt)
		if res.Error == "" {
			value := "true"
			if action == "close" {
				value = "false"
			}
			_ = s.SetPreference(firewallPref, value)
		}
		return output(map[string]any{
			"supported": true, "active": active, "port": *port, "handled": res.Handled,
			"needs_root": res.NeedsRoot, "error": res.Error,
			"command": firewall.ManualCommand(active, *port), "opened": res.Error == "" && action == "open",
		})
	}
	return errors.New("firewall status|open|close [--port N] [--prompt]")
}

// blocksByDefault is true for the firewalls that drop incoming connections once enabled. A
// running nftables or iptables service alone says nothing about what its rules refuse.
func blocksByDefault(active []string) bool {
	for _, a := range active {
		if a == "ufw" || a == "firewalld" {
			return true
		}
	}
	return false
}
