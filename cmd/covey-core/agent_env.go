// What the background agent and an add-on's separate program have in common: the agent's flags, its store and identity, and the services each built-in add-on starts and serves.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/filesproviders"
	"covey/internal/links"
	"covey/internal/opgrant"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transfer"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
)

type agentFlags struct {
	state, name, iface, cidr *string
	port, loopbackPort       *int

	noDiscovery, systemTailnet, showVersion, termuxFiles, disableActions, disableAgentSSH, disableTextShare,
	disableFolderSync, disablePublicShares, deferMigrations, followAndroid *bool

	relayName, relayListen, relayState, relayPushGateway, relayPushClient *string
	relayFleets                                                           stringFlags
}

func parseAgentFlags() *agentFlags {
	f := &agentFlags{
		state:               flag.String("state", "", "private state directory (required)"),
		name:                flag.String("name", "", "device name for first initialization"),
		iface:               flag.String("interface", "wlan0", "LAN interface"),
		cidr:                flag.String("lan-cidr", "", "this device's local LAN IPv4/CIDR (or auto)"),
		port:                flag.Int("port", 8731, "listen port"),
		loopbackPort:        flag.Int("loopback-port", 0, "optional loopback listen port for ADB/SSH tunnels (defaults to --port when >0)"),
		noDiscovery:         flag.Bool("no-discovery", false, "disable mDNS (diagnostic only)"),
		systemTailnet:       flag.Bool("system-tailnet", false, "also listen on existing system Tailscale IP; never reconfigure daemon"),
		showVersion:         flag.Bool("version", false, "print agent version JSON and exit"),
		termuxFiles:         flag.Bool("termux-home-files", false, "enable authorized file management in an unprivileged Termux Home"),
		disableActions:      flag.Bool("no-remote-actions", false, "disable approved agent diagnostics"),
		disableAgentSSH:     flag.Bool("no-agent-ssh", false, "disable mTLS agent SSH stream endpoint"),
		disableTextShare:    flag.Bool("no-text-share", false, "omit incoming text sharing from peer services"),
		disableFolderSync:   flag.Bool("no-folder-sync", false, "omit peer folder sync control"),
		disablePublicShares: flag.Bool("no-public-shares", false, "do not serve owner-selected HTTP/FTP public shares"),
		deferMigrations:     flag.Bool("defer-migrations", false, "leave update migrations to the app, which runs them in the foreground (Android)"),
		// A Server Agent that also relays runs the relay inside this process (relay_embed.go).
		relayName:        flag.String("relay-name", "", "also run a Covey relay under this name inside the agent (Server Agent)"),
		relayListen:      flag.String("relay-listen", "127.0.0.1:4317", "embedded relay address (loopback behind a reverse proxy)"),
		relayState:       flag.String("relay-state", "", "embedded relay state folder (signed policies, push tokens)"),
		relayPushGateway: flag.String("relay-push-gateway", "", "embedded relay: push gateway address"),
		relayPushClient:  flag.String("relay-push-client", "", "embedded relay: Firebase client options for devices"),
		followAndroid:    flag.Bool("follow-android-network", false, "rebind the primary listener without stopping local chats"),
	}
	flag.Var(&f.relayFleets, "relay-fleet", "owner device ID whose devices may use the embedded relay (repeatable)")
	flag.Parse()
	return f
}

// directAgent: Android's second agent on a direct link, which leaves chats to the main one.
func directAgent() bool { return os.Getenv("COVEY_DIRECT_AGENT") == "1" }

type agentEnv struct {
	ctx   context.Context
	flags *agentFlags
	state string
	store *storage.Store
	id    *auth.Identity
	// route is the network interface and address the agent is on now.
	route func() (string, string)

	// deliver hands Covey a connection another device made over a link.
	deliver func(c net.Conn, in links.Incoming)

	// Opened by the first service that needs them.
	providers   func() *filesproviders.Registry
	sharedFiles func() *os.Root
	grants      func() *opgrant.Store

	mu      sync.Mutex
	closers []func()
}

func newAgentEnv(ctx context.Context, f *agentFlags, s *storage.Store, id *auth.Identity, route func() (string, string)) *agentEnv {
	e := &agentEnv{ctx: ctx, flags: f, state: *f.state, store: s, id: id, route: route}
	e.providers = sync.OnceValue(func() *filesproviders.Registry {
		providers := openProviders(s)
		e.onClose(func() { providers.Close() })
		return providers
	})
	e.sharedFiles = sync.OnceValue(func() *os.Root {
		root, err := transfer.OpenSharedFileInbox(e.state)
		if err != nil {
			fmt.Fprintln(os.Stderr, "shared files inbox unavailable:", err)
			return nil
		}
		e.onClose(func() { root.Close() })
		return root
	})
	e.grants = sync.OnceValue(func() *opgrant.Store { return opgrant.Open(e.state) })
	return e
}

func (e *agentEnv) onClose(fn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closers = append(e.closers, fn)
}

func (e *agentEnv) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, fn := range e.closers {
		fn()
	}
	e.closers = nil
}

// lanAddresses is where the agent listens on the local network.
func (e *agentEnv) lanAddresses() []netip.Addr {
	_, cidr := e.route()
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return nil
	}
	return []netip.Addr{p.Addr()}
}

// agentService is what a built-in add-on does in the background agent or in its own program.
type agentService struct {
	// serve connects the peer server to the add-on.
	serve func(e *agentEnv, srv *server.Server)
	// start runs its background work until e.ctx ends; the returned function waits for that.
	start func(e *agentEnv) (wait func())
	// background: its program keeps running while the add-on is on (others start for a request).
	background bool
	// busy keeps a program that has no request from being stopped.
	busy func() bool
	// features answers which capabilities the program can offer now, when that is not fixed.
	features func(state string) []string
}

var agentServices = map[string]agentService{}

// backgroundPrograms keep running while their add-on is on, also when built separately.
var backgroundPrograms = []string{"relay", "tailnet", "wireguard", "agents", "public", "mcp"}

// server is a peer server with every built-in add-on connected.
func (e *agentEnv) server() *server.Server {
	srv := server.New(e.store, e.id, &filesproviders.Registry{})
	srv.StateDir = e.state
	srv.DisableTextShare = *e.flags.disableTextShare
	srv.TermuxFiles = *e.flags.termuxFiles
	srv.DisableAgentSSH = *e.flags.disableAgentSSH
	for _, svc := range agentServices {
		if svc.serve != nil {
			svc.serve(e, srv)
		}
	}
	return srv
}

// startServices starts the background work of built-in add-ons and keeps the separate programs
// of enabled ones running. The returned function waits for them after e.ctx ended.
func (e *agentEnv) startServices(programs *programHost) func() {
	var waits []func()
	for _, svc := range agentServices {
		if svc.start != nil {
			if wait := svc.start(e); wait != nil {
				waits = append(waits, wait)
			}
		}
	}
	if programs != nil {
		waits = append(waits, programs.start())
	}
	return func() {
		for _, wait := range waits {
			wait()
		}
	}
}

// defaultExports offers this device's usual folders when the owner has chosen none.
func defaultExports(s *storage.Store) error {
	exports, err := s.Exports()
	if err != nil {
		return err
	}
	if len(exports) == 0 {
		if home, he := os.UserHomeDir(); he == nil && home != "" {
			_ = s.Export("home", home)
		}
		_ = s.Export("filesystem", "/")
		if _, se := os.ReadDir("/storage/emulated/0"); se == nil {
			_ = s.Export("phone_storage", "/storage/emulated/0")
		}
	}
	endpoint, token := os.Getenv("COVEY_DOCUMENTS_ENDPOINT"), os.Getenv("COVEY_DOCUMENTS_TOKEN")
	if endpoint != "" && token != "" && slices.Contains(strings.Split(os.Getenv("COVEY_DOCUMENTS_KINDS"), ","), "saf") {
		return s.ExportDocuments("saf", "saf")
	}
	return nil
}

// openProviders opens the folders this device offers. One that is gone is skipped.
func openProviders(s *storage.Store) *filesproviders.Registry {
	providers := &filesproviders.Registry{}
	endpoint, token := os.Getenv("COVEY_DOCUMENTS_ENDPOINT"), os.Getenv("COVEY_DOCUMENTS_TOKEN")
	if endpoint != "" && token != "" && slices.Contains(strings.Split(os.Getenv("COVEY_DOCUMENTS_KINDS"), ","), "saf") {
		provider, err := filesproviders.NewDocuments("saf", "saf", endpoint, token)
		if err == nil {
			err = providers.Register(provider)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "document folders unavailable:", err)
		}
	}
	exports, err := s.Exports()
	if err != nil {
		fmt.Fprintln(os.Stderr, "folders unavailable:", err)
	}
	for _, e := range exports {
		if strings.HasPrefix(e.Path, "android-documents://") {
			continue
		}
		f, err := filesproviders.NewNative(e.ID, e.Path)
		if err != nil {
			continue
		}
		if err = providers.Register(f); err != nil {
			f.Close()
			fmt.Fprintln(os.Stderr, "folder unavailable:", err)
		}
	}
	return providers
}
