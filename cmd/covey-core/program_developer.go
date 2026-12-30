//go:build !slim || developer

// Command of the Developer tools add-on.
package main

import (
	"covey/internal/auth"
	"covey/internal/server"
	"covey/internal/storage"
	"os"
)

func init() {
	builtIn["developer"] = true
	agentServices["developer"] = agentService{serve: func(e *agentEnv, srv *server.Server) {
		if srv.Operate == nil { // the chat's grant may include Developer Mode
			srv.Operate = &server.OperateHooks{Grants: e.grants()}
		}
	}}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return devCommand(s, *g.state, a, os.Stdin, func() alertPeerDialer {
			if savedIface, savedCIDR := savedLANContext(*g.state); !explicitRouteFlag("interface") && savedIface != "" {
				*g.iface, *g.cidr = savedIface, savedCIDR
			}
			transport := ""
			if explicitRouteFlag("transport") {
				transport = *g.transportID
			}
			return newPeerDialer(s, id, *g.state, func() (string, string) { return *g.iface, *g.cidr }, transport, *g.endpoint)
		})
	}, "dev")
}
