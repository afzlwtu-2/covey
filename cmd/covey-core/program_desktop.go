//go:build !slim || desktop

// Command of the Remote desktop add-on.
package main

import (
	"covey/internal/auth"
	"covey/internal/remotedesk"
	"covey/internal/server"
	"covey/internal/storage"
)

func init() {
	builtIn["desktop"] = true
	privilegedHelper = remotedesk.HelperMain
	agentServices["desktop"] = agentService{features: func(string) []string { return server.DesktopFeatures() }}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return desktopCommand(s, id, desktopDialArgs{
			state: *g.state, iface: *g.iface, cidr: *g.cidr, controlSocket: *g.controlSocket, tailnetMode: *g.tailnetMode,
			wgBackend: *g.wgBackend, wgTunnelOnly: *g.wgTunnelOnly, transport: *g.transportID, endpoint: *g.endpoint,
		}, a)
	}, "desktop")
}
