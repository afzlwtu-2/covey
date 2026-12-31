// Add-on programs: which add-ons this build contains, the commands they registered, and handing a command over to the separately installed program that owns it.
package main

import (
	"context"
	"covey/internal/addonpack"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/features"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"covey/internal/transport"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

// cliFlags are the parsed global flags. A command may point them at the network it needs.
type cliFlags struct {
	state, iface, cidr, endpoint, transportID, controlSocket, tailnetMode, wgBackend *string

	wgTunnelOnly, syncApproved, followDirect, manualLANContext, requirePullPolicy *bool
}

type (
	earlyCommand  func(g *cliFlags, a []string) error
	localCommand  func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error
	peerCommand   func(ctx context.Context, g *cliFlags, c *command, peerID string, a []string) error
	remoteCommand func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error
)

// builtIn holds the add-ons compiled into this program: all of them in a full build, none in the
// bare Covey, and its own (with what it needs) in an add-on's program (build tags slim,ID).
var builtIn = map[string]bool{}

// The commands of built-in add-ons, by when they run: before the store opens, with the store, with
// a chosen paired device, and connected to it.
var (
	earlyCommands  = map[string]earlyCommand{}
	storeCommands  = map[string]localCommand{}
	peerCommands   = map[string]peerCommand{}
	remoteCommands = map[string]remoteCommand{}
)

func addEarly(run earlyCommand, names ...string) {
	for _, n := range names {
		earlyCommands[n] = run
	}
}

func addLocal(run localCommand, names ...string) {
	for _, n := range names {
		storeCommands[n] = run
	}
}

func addPeer(run peerCommand, names ...string) {
	for _, n := range names {
		peerCommands[n] = run
	}
}

func addRemote(run remoteCommand, names ...string) {
	for _, n := range names {
		remoteCommands[n] = run
	}
}

var (
	errBuiltIn  = errors.New("built in")
	errNotEarly = errors.New("not an early command")
)

// programCommands lists every command an add-on's program owns, also those that work without the
// add-on being on (moduleCommands has the gated ones).
var programCommands = func() map[string]string {
	out := map[string]string{}
	for program, ops := range map[string]string{
		"relay":     "relay relay-invitation relay-pair push-gateway relay-serve",
		"tailnet":   "tailnet tsnet-proxy tsnet-match tailnet-pair tailnet-pair-match",
		"wireguard": "wireguard",
		"files":     "share-files",
		"agents": "chat operator stuck statusline ai hub browser-endpoint browser-stop browser-profiles browser-sync " +
			"mode secret notify",
		"mcp":    "mcp",
		"vaults": "media-serve",
		"sync":   "sync-owner-stop project",
		"tray":   "tray",
		"backup": "app-backup termux-backup",
		"setup":  "ssh-uninstall ssh-uninstall-host ssh-probe discover-ssh peer-maintain",
		"terminal": "agent-ssh-proxy agent-ssh-run port-forward terminal-workspace terminal-open ssh-tab ssh-hosts ssh-run " +
			"guest-open guest-list guest-pull guest-close guest-terminal guest-terminal-approve guest-terminal-revoke " +
			"local-terminal local-terminal-detached ensure-termux-ssh termux-setup",
	} {
		for _, op := range strings.Fields(ops) {
			out[op] = program
		}
	}
	for op, module := range moduleCommands {
		if out[op] == "" {
			out[op] = module
		}
	}
	return out
}()

// quietWithoutProgram are run by other tools' hooks, which must not fail when the add-on is gone.
var quietWithoutProgram = map[string]bool{"notify": true, "stuck": true, "statusline": true}

// programPath is the installed program of an add-on this build does not contain.
func programPath(state, id string) (string, error) {
	path, err := packageStore(state).Resolve(addonpack.Local(id))
	if errors.Is(err, os.ErrNotExist) {
		return "", notInstalled(id)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", addonName(id), err)
	}
	return path, nil
}

func addonName(id string) string {
	if d, ok := features.Find(id); ok {
		return d.Name
	}
	return id
}

func notInstalled(id string) error {
	return fmt.Errorf("%s is not installed: add it in Settings → Add-ons or run covey install %s", addonName(id), id)
}

// containedIn names a program that has another add-on inside.
var containedIn = map[string]string{"mcp": "agents"}

// commandProgram is the program with an add-on's commands: its own, or one that contains it.
func commandProgram(state, id string) (string, error) {
	path, err := programPath(state, id)
	if other := containedIn[id]; err != nil && other != "" {
		if path, otherErr := programPath(state, other); otherErr == nil {
			return path, nil
		}
	}
	return path, err
}

// runProgram replaces this process with the add-on's program when the command is not built in.
func runProgram(state string, a []string) error {
	id := programCommands[a[0]]
	if id == "" || builtIn[id] {
		return errBuiltIn
	}
	if selfexe.Program == id || selfexe.Program != "" && selfexe.Program == containedIn[id] {
		return errors.New("this program does not contain its own add-on") // never start itself again
	}
	path, err := commandProgram(state, id)
	if err != nil {
		if quietWithoutProgram[a[0]] {
			return nil
		}
		return err
	}
	return syscall.Exec(path, os.Args, selfexe.Environ(os.Environ()))
}

// peerDialer dials paired devices for a command that may come from a notification button, where
// nobody passes the link: use the app's saved one, else the one the running agent listens on.
func (g *cliFlags) peerDialer(s *storage.Store, id *auth.Identity) alertPeerDialer {
	if !explicitRouteFlag("interface") && !explicitRouteFlag("lan-cidr") {
		if iface, cidr := savedLANContext(*g.state); iface != "" {
			*g.iface, *g.cidr = iface, cidr
		} else if iface, cidr := agentLANContext(*g.state); iface != "" {
			*g.iface, *g.cidr = iface, cidr
		}
	}
	transport := ""
	if explicitRouteFlag("transport") {
		transport = *g.transportID
	}
	return newPeerDialer(s, id, *g.state, func() (string, string) { return *g.iface, *g.cidr }, transport, *g.endpoint)
}

// linkCall is how a command reaches a device over link id, by the global flags.
func (g *cliFlags) linkCall(id string, s *storage.Store, self *auth.Identity) linkCall {
	return linkCall{state: *g.state, store: s, id: self,
		options: linkOptions(id, *g.controlSocket, *g.tailnetMode, *g.wgBackend, *g.wgTunnelOnly)}
}
