//go:build !slim || terminal

// Commands of the Remote terminal add-on: shells, SSH and port forwards between devices, saved SSH accounts and local terminal tabs.
package main

import (
	"bufio"
	"context"
	"covey/internal/auth"
	"covey/internal/bootstrap"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"covey/internal/transport/relay"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

func init() {
	builtIn["terminal"] = true
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 2 {
			return errors.New("agent-ssh-proxy PEER")
		}
		peer, ok := matchAgentSSHPeer(s, a[1])
		if !ok {
			if p2, pErr := s.Peer(a[1]); pErr == nil && p2.Status == "paired" {
				peer = p2
				ok = true
			}
		}
		if !ok {
			return errors.New("paired peer not found for Covey agent SSH")
		}
		// From ssh_config (ssh NAME) no route flags are passed: race every allowed route
		// (direct LAN on the current network, then covey-relay) instead of the CLI's LAN default.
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
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		conn, ep, err := dialAgentSSHStream(
			ctx, s, id, peer.ID,
			*g.state, *g.iface, *g.cidr, *g.controlSocket, *g.tailnetMode, *g.wgBackend, *g.wgTunnelOnly,
			*g.transportID, *g.endpoint,
		)
		if err != nil {
			return err
		}
		defer conn.Close()
		if ep == relay.EndpointHost && *g.followDirect {
			// A tmux workspace survives a reconnect: once a direct route answers, end the
			// relay stream so the terminal's reconnect loop comes back over it.
			lanIface, lanCIDR := *g.iface, *g.cidr
			go func() {
				if waitForDirect(ctx, s, id, peer.ID, *g.state, func() (string, string) {
					return currentLAN(*g.state, lanIface, lanCIDR)
				}, nil) {
					fmt.Fprint(os.Stderr, "\r\nCovey: a direct link is available. Moving off the relay...\r\n")
					_ = conn.Close()
				}
			}()
		}
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(conn, os.Stdin)
			if cw, ok := conn.(interface{ CloseWrite() error }); ok {
				_ = cw.CloseWrite()
			}
			close(done)
		}()
		_, _ = io.Copy(os.Stdout, conn)
		_ = conn.Close()
		// ssh learns the stream ended from our stdout, not from its next keepalive.
		_ = os.Stdout.Close()
		<-done
		return nil
	}, "agent-ssh-proxy")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 3 {
			return errors.New("port-forward PEER PORT")
		}
		peer, ok := matchAgentSSHPeer(s, a[1])
		if !ok {
			if p2, pErr := s.Peer(a[1]); pErr == nil && p2.Status == "paired" {
				peer = p2
				ok = true
			}
		}
		if !ok {
			return errors.New("paired peer not found for port forwarding")
		}
		// Race every allowed route, as agent-ssh-proxy does.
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
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return portForwardCommand(ctx, func(ctx context.Context) (net.Conn, error) {
			conn, _, err := dialAgentSSHStream(ctx, s, id, peer.ID, *g.state, *g.iface, *g.cidr, *g.controlSocket,
				*g.tailnetMode, *g.wgBackend, *g.wgTunnelOnly, *g.transportID, *g.endpoint)
			return conn, err
		}, a[2], os.Stdin, os.Stdout)
	}, "port-forward")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 2 || a[1] != "-" {
			return errors.New("agent-terminal - (reads JSON session request followed by terminal frames)")
		}
		frames := bufio.NewScanner(os.Stdin)
		frames.Buffer(make([]byte, 4096), 64<<10)
		var req agentTerminalRequest
		if !frames.Scan() || json.Unmarshal(frames.Bytes(), &req) != nil {
			return errors.New("invalid agent terminal session request")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runAgentTerminalSession(
			ctx, s, id,
			*g.state, *g.iface, *g.cidr, *g.controlSocket, *g.tailnetMode, *g.wgBackend, *g.wgTunnelOnly,
			req, frames,
		)
	}, "agent-terminal")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 2 || a[1] != "-" {
			return errors.New("agent-ssh-run - (reads JSON request from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req agentSSHRunRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		res, ce := runAgentSSHCommand(
			sigCtx, s, id,
			*g.state, *g.iface, *g.cidr, *g.controlSocket, *g.tailnetMode, *g.wgBackend, *g.wgTunnelOnly,
			req, func(stream, chunk string) {
				evt, _ := json.Marshal(map[string]any{
					"ssh_output": true,
					"stream":     stream,
					"chunk":      chunk,
				})
				fmt.Fprintln(os.Stderr, string(evt))
			},
		)
		if ce != nil {
			return ce
		}
		return output(res)
	}, "agent-ssh-run")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if runtime.GOOS != "android" || len(a) != 2 || (a[1] != "running" && a[1] != "stop") {
			return errors.New("terminal-workspace running|stop")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return bootstrap.ManageAndroidTerminalWorkspace(ctx, *g.state, a[1] == "stop")
	}, "terminal-workspace")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 2 {
			return errors.New("ssh-tab SOCKET")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		opts, err := sshOptions(ctx, s, bootstrap.TailnetOptions{StateDir: *g.state, ControlSocket: *g.controlSocket, Mode: *g.tailnetMode})
		if err != nil {
			return err
		}
		return bootstrap.RunSSHTab(ctx, opts, s, a[1])
	}, "ssh-tab")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		policy, pe := s.NetworkPolicy(context.Background(), nil)
		if pe != nil {
			return pe
		}
		return guestCommand(s, bootstrap.TailnetOptions{
			StateDir: *g.state, ControlSocket: *g.controlSocket, Mode: *g.tailnetMode, NetworkPolicy: policy,
		}, a)
	}, "guest-open", "guest-list", "guest-pull", "guest-close", "guest-terminal", "guest-terminal-approve", "guest-terminal-revoke", "local-terminal")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return sshHostsCommand(s, bootstrap.TailnetOptions{StateDir: *g.state, ControlSocket: *g.controlSocket, Mode: *g.tailnetMode}, a)
	}, "ssh-hosts")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 2 || a[1] != "-" {
			return errors.New("ssh-run - (reads JSON request from stdin)")
		}
		rawReq, re := io.ReadAll(io.LimitReader(os.Stdin, 65536))
		if re != nil {
			return re
		}
		var req bootstrap.ExecRequest
		if re = json.Unmarshal(rawReq, &req); re != nil {
			return re
		}
		req.Tailnet = bootstrap.TailnetOptions{
			StateDir:      *g.state,
			ControlSocket: *g.controlSocket,
			Mode:          *g.tailnetMode,
		}
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		res, ce := bootstrap.RunCommandStreaming(sigCtx, req, func(stream, chunk string) {
			evt, _ := json.Marshal(map[string]any{
				"ssh_output": true,
				"stream":     stream,
				"chunk":      chunk,
			})
			fmt.Fprintln(os.Stderr, string(evt))
		})
		if ce != nil {
			return ce
		}
		return output(res)
	}, "ssh-run")
	addEarly(func(g *cliFlags, a []string) error {
		exe, _ := selfexe.Path()
		var enableSSHD *bool
		for _, arg := range a[1:] {
			switch arg {
			case "--openssh=true":
				v := true
				enableSSHD = &v
			case "--openssh=false":
				v := false
				enableSSHD = &v
			}
		}
		if err := bootstrap.EnsureTermuxSSHWithMode(*g.state, exe, enableSSHD, *g.iface, *g.cidr); err != nil {
			return err
		}
		return output(map[string]bool{"ok": true})
	}, "ensure-termux-ssh")
	addEarly(func(g *cliFlags, a []string) error {
		setup := flag.NewFlagSet("termux-setup", flag.ContinueOnError)
		mode := setup.String("mode", "base", "base, tools, ssh-client, openssh, or adb")
		archive := setup.String("archive", "", "verified upstream release archive")
		digest := setup.String("release-sha256", "", "published upstream archive digest")
		if err := setup.Parse(a[1:]); err != nil {
			return err
		}
		if setup.NArg() != 0 {
			return errors.New("unexpected Termux setup argument")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
		defer cancel()
		exe, _ := selfexe.Path()
		return bootstrap.SetupTermuxEnvironment(ctx, *g.state, exe, *mode, *archive, *digest, func(line string) {
			fmt.Println(line)
		})
	}, "termux-setup")
	addEarly(func(g *cliFlags, a []string) error {
		return detachedTerminalCommand(*g.state, a[1:])
	}, "local-terminal-detached")
	addEarly(func(g *cliFlags, a []string) error {
		// terminal-open - : {"remote": {...}, "emulator": "alacritty -e"} on stdin.
		var request bootstrap.ExternalTerminalRequest
		if len(a) != 2 || a[1] != "-" {
			return errors.New("terminal-open - (reads a JSON request from stdin)")
		}
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&request); err != nil {
			return errors.New("invalid terminal-open request")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := bootstrap.OpenExternalTerminal(ctx, *g.state, request)
		if err != nil {
			return err
		}
		return output(result)
	}, "terminal-open")
	addEarly(func(g *cliFlags, a []string) error {
		if runtime.GOOS != "android" || len(a) != 3 && len(a) != 4 || a[1] != "open" {
			return errNotEarly
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		client := ""
		if len(a) == 4 {
			client = a[3]
		}
		return bootstrap.OpenAndroidTerminalDirectory(ctx, *g.state, a[2], client)
	}, "terminal-workspace")
}
