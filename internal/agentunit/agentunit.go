// Package agentunit describes the Linux user service that runs the Covey agent.
package agentunit

import (
	"fmt"
	"strings"
)

// Name is the user service that runs the agent.
const Name = "covey-agent.service"

// File returns the user-level systemd unit that runs `covey-core agent`.
func File(binPath, stateDir, iface, cidr string, port int, withSystemTailnet bool) string {
	if strings.TrimSpace(iface) == "" {
		iface = "auto"
	}
	if strings.TrimSpace(cidr) == "" {
		cidr = "auto"
	}
	execArgs := fmt.Sprintf("%s agent --state %s --interface %s --lan-cidr %s --port %d", binPath, stateDir, iface, cidr, port)
	if withSystemTailnet {
		execArgs += " --system-tailnet"
	}
	return fmt.Sprintf(`[Unit]
Description=Covey peer agent
StartLimitIntervalSec=0
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
`, execArgs)
}
