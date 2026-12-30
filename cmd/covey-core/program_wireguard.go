//go:build !slim || wireguard

// The WireGuard link: a tunnel in this computer's kernel or the one Covey runs itself (covey-wg), and the `wireguard` commands.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/links"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/tailnetipc"
	"covey/internal/transport"
	"covey/internal/transport/wireguard"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
)

var wireguardOverlay = &overlay{link: "wireguard", addresses: wireGuardAddresses,
	listen: func(ctx context.Context, address string) (net.Listener, server.TailnetTagSource, error) {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
		return ln, nil, err
	}}

func init() {
	builtIn["wireguard"] = true
	linkParts["wireguard"] = linkPart{
		open: func(_ context.Context, c linkCall) (transport.Provider, error) {
			return wireGuardProvider(c.state, c.options["backend"], c.options["tunnel_only"] != ""), nil
		},
		status: func(ctx context.Context, c linkCall) links.Reply { return wireguardOverlay.status(ctx, c.state) },
	}
	agentServices["wireguard"] = agentService{start: wireguardOverlay.run}
	addLocal(wireguardCommand, "wireguard")
}

func wireGuardProvider(state, backend string, tunnelOnly bool) *wireguard.Provider {
	if backend == "" {
		backend = wireguard.BackendAuto
	}
	return &wireguard.Provider{StateDir: state, BackendMode: backend, TunnelOnly: tunnelOnly,
		Control: tailnetipc.Client{Socket: filepath.Join(state, "wireguard", "control.sock")}}
}

// wireGuardAddresses are this computer's addresses in tunnels of its kernel.
func wireGuardAddresses(context.Context) []netip.Addr {
	var out []netip.Addr
	for _, name := range kernelWireGuard() {
		ifc, err := net.InterfaceByName(name)
		if err != nil {
			continue
		}
		addresses, _ := ifc.Addrs()
		for _, a := range addresses {
			if p, err := netip.ParsePrefix(a.String()); err == nil && privateOverlayAddress(p.Addr()) {
				out = append(out, p.Addr())
			}
		}
	}
	return out
}

func wireguardCommand(g *cliFlags, _ *storage.Store, _ *auth.Identity, a []string) error {
	if len(a) < 2 {
		return errors.New("wireguard status|import-conf|remove-conf|add-peer|probe")
	}
	switch a[1] {
	case "status":
		cfg, we := wireguard.LoadConfig(*g.state)
		if errors.Is(we, wireguard.ErrNotConfigured) {
			return output(map[string]any{
				"configured":      false,
				"backend":         wireguard.DetectBackend(*g.wgBackend),
				"public_key":      "",
				"local_tunnel_ip": "",
				"peers":           []wireguard.PeerConfig{},
			})
		}
		if we != nil {
			return we
		}
		return output(map[string]any{
			"configured":             true,
			"imported":               cfg.Imported,
			"default_route_stripped": cfg.DefaultRouteStripped,
			"scoped_allowed_ips":     cfg.ScopedAllowedIPs,
			"backend":                wireguard.DetectBackend(*g.wgBackend),
			"public_key":             cfg.PublicKey,
			"local_tunnel_ip":        cfg.LocalTunnelIP,
			"listen_port":            cfg.ListenPort,
			"peers":                  cfg.Peers,
		})
	case "import-conf":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("wireguard import-conf - (reads .conf content from stdin)")
		}
		rawConf, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		cfg, we := wireguard.ImportConf(*g.state, string(rawConf))
		if we != nil {
			return we
		}
		return output(map[string]any{
			"configured":             true,
			"imported":               cfg.Imported,
			"default_route_stripped": cfg.DefaultRouteStripped,
			"scoped_allowed_ips":     cfg.ScopedAllowedIPs,
			"backend":                wireguard.DetectBackend(*g.wgBackend),
			"public_key":             cfg.PublicKey,
			"local_tunnel_ip":        cfg.LocalTunnelIP,
			"listen_port":            cfg.ListenPort,
			"peers":                  cfg.Peers,
		})
	case "remove-conf":
		if we := wireguard.DeleteConfig(*g.state); we != nil {
			return we
		}
		return output(map[string]any{"configured": false})
	case "init":
		return errors.New("WireGuard never auto-generates keys; import a .conf file with wireguard import-conf -")
	case "add-peer":
		if len(a) != 3 || a[2] != "-" {
			return errors.New("wireguard add-peer - (reads PeerConfig JSON from stdin)")
		}
		rawP, re := io.ReadAll(io.LimitReader(os.Stdin, 16384))
		if re != nil {
			return re
		}
		var peerCfg wireguard.PeerConfig
		if re = json.Unmarshal(rawP, &peerCfg); re != nil {
			return re
		}
		cfg, we := wireguard.UpsertPeer(*g.state, peerCfg)
		if we != nil {
			return we
		}
		return output(map[string]any{"status": "peer_saved", "peers": cfg.Peers})
	case "probe":
		if len(a) != 3 {
			return errors.New("wireguard probe TUNNEL_IP:PORT")
		}
		wp := &wireguard.Provider{
			StateDir:    *g.state,
			Control:     tailnetipc.Client{Socket: filepath.Join(*g.state, "wireguard", "control.sock")},
			BackendMode: *g.wgBackend,
		}
		cand, we := wp.Probe(context.Background(), transport.Candidate{Endpoint: a[2], Transport: wp.ID()})
		if we != nil {
			return we
		}
		return output(cand)
	default:
		return errors.New("unknown wireguard subcommand")
	}
}
