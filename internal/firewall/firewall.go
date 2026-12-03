// Package firewall opens (and closes) Covey's agent port in the Linux firewall.
//
// Covey's promise is that a paired phone can reach this computer whatever address it has this
// minute, so the port is opened for every source and interface, not for the subnet the
// computer was on at install time. Every connection is mutually authenticated, so an open
// port is not an open service. The work needs root; this package runs the embedded script
// as root through sudo or polkit, and never prompts unless asked to.
package firewall

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

//go:embed firewall_linux.sh
var script string

// DefaultPort is the Covey agent port.
const DefaultPort = 8731

// Script returns the root script. Run it as `bash -c "$script" bash open|close PORT`.
func Script() string { return script }

// Active lists the firewalls that look active, without needing root.
func Active(ctx context.Context) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	var out []string
	for _, unit := range []string{"ufw", "firewalld", "nftables", "netfilter-persistent", "iptables"} {
		if exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run() == nil {
			out = append(out, unit)
		}
	}
	return out
}

// Result says what a run did.
type Result struct {
	Handled   []string `json:"handled,omitempty"`
	NeedsRoot bool     `json:"needs_root,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// Run applies action ("open" or "close") for port. Escalation is root already, then
// `sudo -n`, then (only when prompt is true) pkexec, which shows the desktop's password dialog.
func Run(ctx context.Context, action string, port int, prompt bool) Result {
	var res Result
	if runtime.GOOS != "linux" {
		res.Error = "the firewall helper is for Linux"
		return res
	}
	if action != "open" && action != "close" {
		res.Error = "action must be open or close"
		return res
	}
	if port <= 0 || port > 65535 {
		res.Error = "invalid port"
		return res
	}
	p := strconv.Itoa(port)
	var cmd *exec.Cmd
	switch {
	case os.Geteuid() == 0:
		cmd = exec.CommandContext(ctx, "bash", "-c", script, "bash", action, p)
	case exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil:
		cmd = exec.CommandContext(ctx, "sudo", "-n", "bash", "-c", script, "bash", action, p)
	case prompt:
		pk, err := exec.LookPath("pkexec")
		if err != nil {
			res.NeedsRoot = true
			res.Error = "administrator access is needed and pkexec is not installed"
			return res
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cmd = exec.CommandContext(ctx, pk, "bash", "-c", script, "bash", action, p)
	default:
		res.NeedsRoot = true
		res.Error = "administrator access is needed"
		return res
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		res.Error = msg
		var ee *exec.ExitError
		if errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127) {
			res.NeedsRoot = true // polkit dialog dismissed or not authorised
		}
		return res
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			res.Handled = append(res.Handled, line)
		}
	}
	for _, line := range res.Handled {
		if strings.HasSuffix(line, ": failed") {
			res.Error = line
		}
	}
	return res
}

// ManualCommand is what to type when nothing here could escalate: one line per active firewall.
func ManualCommand(active []string, port int) string {
	p := strconv.Itoa(port)
	for _, a := range active {
		switch a {
		case "ufw":
			return "sudo ufw allow " + p + "/tcp comment 'Covey agent'"
		case "firewalld":
			return "sudo firewall-cmd --permanent --add-port=" + p + "/tcp && sudo firewall-cmd --reload"
		}
	}
	return "sudo iptables -I INPUT 1 -p tcp --dport " + p + " -j ACCEPT"
}
