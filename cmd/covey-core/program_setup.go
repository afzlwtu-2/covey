//go:build !slim || setup

// Commands of the Set up over SSH add-on: find, install, maintain and remove Covey on a Linux computer.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/storage"
	"covey/protocol"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

func init() {
	builtIn["setup"] = true
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 3 || a[2] != "-" {
			return errors.New("peer-maintain PEER - (reads a JSON request from stdin)")
		}
		// Like agent-ssh-proxy: without route flags, race every allowed route.
		explicit := map[string]bool{}
		flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
		if !explicit["transport"] {
			*g.transportID = ""
		}
		if !explicit["interface"] && !explicit["lan-cidr"] {
			if savedIface, savedCIDR := savedLANContext(*g.state); savedIface != "" {
				*g.iface, *g.cidr = savedIface, savedCIDR
			}
		}
		return peerMaintainCommand(*g.state, s, id, a[1], os.Stdin, func(ctx context.Context, peerID string) (net.Conn, string, error) {
			return dialAgentSSHStream(ctx, s, id, peerID, *g.state, *g.iface, *g.cidr, *g.controlSocket, *g.tailnetMode, *g.wgBackend, *g.wgTunnelOnly, *g.transportID, *g.endpoint)
		})
	}, "peer-maintain")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		var pos []string
		probeTransport := ""
		for i := 1; i < len(a); i++ {
			switch a[i] {
			case "--transport":
				if i+1 >= len(a) {
					return errors.New("missing value for --transport")
				}
				i++
				probeTransport = a[i]
			case "--remote-approved": // ignored; older apps pass it
			default:
				pos = append(pos, a[i])
			}
		}
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("ssh-probe HOST [PORT]")
		}
		port := 22
		if len(pos) == 2 {
			_, _ = fmt.Sscan(pos[1], &port)
		}
		opts, pe := sshOptions(context.Background(), s, bootstrap.TailnetOptions{
			SSHTransport:  probeTransport,
			StateDir:      *g.state,
			ControlSocket: *g.controlSocket,
			Mode:          *g.tailnetMode,
		})
		if pe != nil {
			return pe
		}
		probe, pe := bootstrap.InspectHostWithOptions(context.Background(), pos[0], port, opts)
		if pe != nil {
			return pe
		}
		return output(probe)
	}, "ssh-probe")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 2 || a[1] != "-" {
			return errors.New("ssh-bootstrap - (reads JSON request from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 64<<10+maxPreset))
		if re != nil {
			return re
		}
		var req bootstrap.Request
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		if req.Packages, re = setupPackages(*g.state); re != nil {
			return re
		}
		if req.Port == 0 {
			req.Port = 22
		}
		var upgrade *storage.SSHHost
		if req.SSHHostID != "" {
			host, err := s.SSHHost(context.Background(), req.SSHHostID)
			if err != nil {
				return err
			}
			if (!req.AutoPair && !req.Reinstall) || req.Host != host.Host || req.User != host.User || req.Port != host.Port || req.ExpectedHostKey != host.Fingerprint {
				return errors.New("SSH agent maintenance requires the verified saved account")
			}
			if req.Reinstall {
				req.ServiceUser = host.ServiceUser
				req.Transport = host.Transport
			}
			upgrade = &host
		} else if req.Reinstall {
			return errors.New("save and verify the SSH account before reinstalling Covey")
		}
		if req.PreferredRoute == "" && req.Transport == "tailnet" {
			req.PreferredRoute = "tailnet"
		}
		req.LocalIface = *g.iface
		req.LocalCIDR = *g.cidr
		req.Tailnet, re = sshOptions(context.Background(), s, bootstrap.TailnetOptions{
			SSHTransport:  req.Transport,
			StateDir:      *g.state,
			ControlSocket: *g.controlSocket,
			Mode:          *g.tailnetMode,
		})
		if re != nil {
			return re
		}
		if len(req.Relays) > 0 {
			// Relays are opt-in per install: only the ones the user picked.
			ownerRelay, _ := s.RelaySettings(context.Background())
			if !ownerRelay.Enabled || !ownerRelay.IsOwner(id.ID) {
				return errors.New("set up covey-relay on this device before choosing relays for a new device")
			}
			switch req.RelayClass {
			case "":
				req.RelayClass = "limited"
			case "limited", "trusted":
			default:
				return errors.New("relay_class must be limited or trusted")
			}
			req.RelayJoin = []string{"relay", "join", "--fleet", id.ID}
			for _, name := range req.Relays {
				found := false
				for _, r := range ownerRelay.Relays {
					if r.Name == name {
						target := r.URL
						if r.Fallback != "" {
							target += "," + r.Fallback
						}
						req.RelayJoin = append(req.RelayJoin, "--relay", r.Name+"="+target)
						found = true
					}
				}
				if !found {
					return fmt.Errorf("unknown relay %q", name)
				}
			}
		}
		for i, tag := range req.Tags {
			norm, terr := storage.NormalizeACLTag(tag)
			if terr != nil {
				return terr
			}
			req.Tags[i] = norm
		}
		if re = presetForInstall(*g.state, s, &req); re != nil {
			return re
		}
		setupCtx, cancelSetup := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancelSetup()
		res, be := bootstrap.Bootstrap(setupCtx, s, id, req)
		if be != nil {
			if !res.AgentInstalled {
				return be
			}
			res.SetupError = be.Error()
		}
		if res.PairedPeerID != "" {
			if req.Server && res.ServerError == "" {
				notePeerKind(s, *g.state, res.PairedPeerID, protocol.DeviceKindServer)
			}
			if err := recordBootstrapSSHAccount(context.Background(), s, req, res, upgrade); err != nil {
				res.AssociationError = err.Error()
			}
			if len(req.Tags) > 0 {
				if _, err := s.SetPeerTags(context.Background(), res.PairedPeerID, req.Tags); err != nil {
					res.TagsError = err.Error()
				}
			}
			if req.Group != "" {
				if err := s.SetPeerGroup(context.Background(), res.PairedPeerID, req.Group); err != nil {
					res.GroupError = err.Error()
				}
			}
			if res.RelayJoined {
				// The user chose relays and their access for this device during setup.
				if cfg, err := s.RelaySettings(context.Background()); err == nil {
					if cfg.Peers[res.PairedPeerID] != req.RelayClass {
						cfg.Peers[res.PairedPeerID] = req.RelayClass
						if _, err = s.SaveRelaySettings(context.Background(), cfg); err == nil {
							pctx, pcancel := context.WithTimeout(context.Background(), 20*time.Second)
							if perr := programJSON(pctx, *g.state, relayLink, nil, &json.RawMessage{}, "relay", "push"); perr != nil {
								res.RelayError = "policy push: " + perr.Error()
							}
							pcancel()
						}
					}
				}
			}
		}
		if res.RelayHost != "" {
			// The new Server Agent relays for this device's devices: add it to this device's
			// relays (the relay may take a moment to start) and push the policy.
			var addErr error
			for i := 0; i < 10; i++ {
				actx, acancel := context.WithTimeout(context.Background(), 10*time.Second)
				addErr = programJSON(actx, *g.state, relayLink, nil, &json.RawMessage{}, "relay", "add", res.RelayHost, "--fleet", id.ID)
				acancel()
				if addErr == nil {
					res.Steps = append(res.Steps, "Added relay "+req.RelayName+" to this device's relays")
					break
				}
				time.Sleep(time.Second)
			}
			if addErr != nil {
				res.RelayError = "add the new relay: " + addErr.Error()
			}
		}
		return output(res)
	}, "ssh-bootstrap")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 3 || a[2] != "-" {
			return errors.New("ssh-uninstall DEVICE_ID - or ssh-uninstall-host SSH_HOST_ID - (reads JSON credentials from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req bootstrap.UninstallRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		fromSSH := a[0] == "ssh-uninstall-host"
		if fromSSH {
			host, err := s.SSHHost(context.Background(), a[1])
			if err != nil {
				return err
			}
			req.Host, req.Port, req.User, req.ExpectedHostKey = host.Host, host.Port, host.User, host.Fingerprint
			req.ServiceUser = host.ServiceUser
			req.Transport = host.Transport
		} else if _, err := s.Peer(a[1]); err != nil {
			return err
		}
		req.Tailnet, re = sshOptions(context.Background(), s, bootstrap.TailnetOptions{
			SSHTransport:  req.Transport,
			StateDir:      *g.state,
			ControlSocket: *g.controlSocket,
			Mode:          *g.tailnetMode,
		})
		if re != nil {
			return re
		}
		uctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		defer cancel()
		peerID := a[1]
		if fromSSH {
			var err error
			peerID, err = bootstrap.UninstallSSHHost(uctx, req)
			if err != nil {
				return err
			}
			if _, err := s.Peer(peerID); errors.Is(err, sql.ErrNoRows) || peerID == "" {
				return output(map[string]string{"status": "uninstalled"})
			} else if err != nil {
				return fmt.Errorf("agent uninstalled, but checking local pairing failed: %w", err)
			}
		} else if err := bootstrap.Uninstall(uctx, peerID, req); err != nil {
			return err
		}
		if err := s.RemovePeer(peerID); err != nil {
			return fmt.Errorf("laptop agent was uninstalled, but local removal failed: %w", err)
		}
		return output(map[string]string{"status": "uninstalled"})
	}, "ssh-uninstall", "ssh-uninstall-host")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		var req bootstrap.DiscoverRequest
		if len(a) >= 2 && a[1] == "-" {
			rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
			if re != nil {
				return re
			}
			if len(rawReq) > 0 {
				if re = json.Unmarshal(rawReq, &req); re != nil {
					return re
				}
			}
		}
		req.Tailnet = bootstrap.TailnetOptions{
			StateDir:      *g.state,
			ControlSocket: *g.controlSocket,
			Mode:          *g.tailnetMode,
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer dcancel()
		found, de := bootstrap.DiscoverSSH(dctx, s, req)
		if de != nil {
			return de
		}
		return output(found)
	}, "discover-ssh")
}
