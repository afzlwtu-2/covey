// Links other than direct LAN and TCP: each is an add-on's program or a plugin that Covey dials and hears from through one contract (internal/links). The code of Covey's own links is only in their programs and in a full build.
package main

import (
	"cmp"
	"context"
	"covey/internal/addonpack"
	"covey/internal/auth"
	"covey/internal/features"
	"covey/internal/links"
	"covey/internal/netstats"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/protocol"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// linkCall is what a link needs to know to reach a paired device.
type linkCall struct {
	state string
	store *storage.Store
	id    *auth.Identity
	// options are the owner's choices for this link (linkOptions).
	options map[string]string
	// network limits streams to one network, when set.
	network func() (string, error)
}

// linkPart is a link compiled into this program.
type linkPart struct {
	open   func(ctx context.Context, c linkCall) (transport.Provider, error)
	status func(ctx context.Context, c linkCall) links.Reply
}

var linkParts = map[string]linkPart{}

func linkSocket(state, id string) string { return filepath.Join(state, "programs", id+".sock") }

// linkIncomingPath is where links hand Covey the connections of other devices.
func linkIncomingPath(state string) string { return filepath.Join(state, "programs", "incoming.sock") }

// ownLink reports whether id is one of Covey's own links, which are add-ons.
func ownLink(id string) bool {
	d, ok := features.Find(id)
	return ok && d.Link
}

// linkOn reports whether a link is on (an add-on) or installed (a plugin).
func linkOn(state string, s *storage.Store, id string) bool {
	if ownLink(id) {
		return s.ModuleEnabled(id)
	}
	return slices.Contains(pluginLinks(state), id)
}

func pluginLinks(state string) []string {
	entries, err := packageStore(state).List()
	if err != nil {
		return nil
	}
	var out []string
	for id, e := range entries {
		if _, kind, _ := addonpack.Split(id); e.Link && id == addonpack.Local(kind) {
			out = append(out, kind)
		}
	}
	slices.Sort(out)
	return out
}

// linksOn lists every link that is on.
func linksOn(state string, s *storage.Store) []string {
	var out []string
	inv, err := s.Modules()
	if err != nil {
		return nil
	}
	for _, d := range features.Catalog {
		if d.Link && inv.Has(d.ID) {
			out = append(out, d.ID)
		}
	}
	return append(out, pluginLinks(state)...)
}

// linkOptions passes the link choices of the global flags on in the links' own terms.
func linkOptions(id, socket, mode, backend string, tunnelOnly bool) map[string]string {
	out := map[string]string{}
	set := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	switch id {
	case "tailnet":
		set("socket", socket)
		set("mode", mode)
		// The app's view of a Tailscale VPN that runs beside it on Android.
		set("vpn", os.Getenv("COVEY_SYSTEM_TAILNET_HANDLE"))
		set("vpn_ip", os.Getenv("COVEY_SYSTEM_TAILNET_IP"))
	case "wireguard":
		set("backend", backend)
		if tunnelOnly {
			set("tunnel_only", "1")
		}
	}
	return out
}

// openLink is the transport for a link that is on.
func openLink(ctx context.Context, id string, c linkCall) (transport.Provider, error) {
	if !linkOn(c.state, c.store, id) {
		return nil, notInstalled(id)
	}
	if part, ok := linkParts[id]; ok {
		return part.open(ctx, c)
	}
	return linkProgram(c.state, id, c), nil
}

func linkProgram(state, id string, c linkCall) *links.Provider {
	return &links.Provider{Link: id, Socket: linkSocket(state, id), Options: c.options, Network: c.network,
		Cost: transport.NetworkCost{Internet: true, Relayed: id == relayLink},
		Start: func(ctx context.Context) error {
			_, err := askAgent(ctx, state, doorRequest{Start: id})
			return err
		}}
}

// tunnelLook is how often the agent looks for a tunnel that came up.
const tunnelLook = 10 * time.Second

// tunnelPresent reports whether this device has a tunnel of Tailscale or WireGuard: the system's,
// or the node Covey runs itself.
func tunnelPresent(state, id string) bool {
	if _, err := os.Stat(filepath.Join(state, id, "control.sock")); err == nil || runtime.GOOS != "linux" {
		return err == nil
	}
	switch id {
	case "tailnet":
		found, _ := filepath.Glob("/sys/class/net/tailscale*")
		return len(found) > 0
	case "wireguard":
		return len(kernelWireGuard()) > 0
	}
	return false
}

// kernelWireGuard lists the WireGuard interfaces of this computer. (`ip address show type
// wireguard` lists every interface while the kernel module is not loaded.)
func kernelWireGuard() []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	var out []string
	found, _ := filepath.Glob("/sys/class/net/*/uevent")
	for _, file := range found {
		if raw, err := os.ReadFile(file); err == nil && slices.Contains(strings.Split(string(raw), "\n"), "DEVTYPE=wireguard") {
			out = append(out, filepath.Base(filepath.Dir(file)))
		}
	}
	return out
}

// linkStatus asks a link that is on how it is, without starting it.
func linkStatus(ctx context.Context, state string, s *storage.Store, id string) (links.Reply, error) {
	c := linkCall{state: state, store: s}
	if part, ok := linkParts[id]; ok {
		return part.status(ctx, c), nil
	}
	p := linkProgram(state, id, c)
	p.Start = nil
	r, err := p.Status(ctx)
	var refused *net.OpError
	if ownLink(id) && errors.As(err, &refused) && refused.Op == "dial" {
		return links.Reply{State: links.Off}, nil // it runs once there is something to carry
	}
	return r, err
}

// linkEndpoints lists where other devices reach this one, by link.
func linkEndpoints(ctx context.Context, state string, s *storage.Store) map[string][]string {
	ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	out := map[string][]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, id := range linksOn(state, s) {
		wg.Go(func() {
			r, err := linkStatus(ctx, state, s, id)
			if err != nil || r.State != links.Running || len(r.Endpoints) == 0 {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			out[id] = r.Endpoints[:min(len(r.Endpoints), 4)]
		})
	}
	wg.Wait()
	return out
}

func linkEndpoint(ctx context.Context, state string, s *storage.Store, id string) string {
	if !linkOn(state, s, id) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	if r, err := linkStatus(ctx, state, s, id); err == nil && r.State == links.Running && len(r.Endpoints) > 0 {
		return r.Endpoints[0]
	}
	return ""
}

// recordPeerLinks remembers where a paired device can be reached by the link plugins that are
// installed here too. The device named the addresses itself over its verified connection, and
// every later connection checks its identity again.
func recordPeerLinks(s *storage.Store, state, peer string, caps *protocol.DeviceCapabilities) {
	if caps == nil || len(caps.Links) == 0 {
		return
	}
	for _, id := range pluginLinks(state) {
		if eps := caps.Links[id]; len(eps) > 0 {
			_ = s.RecordVerifiedEndpoint(peer, id, eps[0])
		}
	}
}

// pluginLinkNames is what the installed plugins that are links call themselves.
func pluginLinkNames(state string) map[string]string {
	ids := pluginLinks(state)
	if len(ids) == 0 {
		return nil
	}
	entries, _ := packageStore(state).List()
	out := map[string]string{}
	for _, id := range ids {
		out[id] = cmp.Or(entries[addonpack.Local(id)].Name, id)
	}
	return out
}

// linksCommand: links — every link that is on and how it is.
func linksCommand(state string, s *storage.Store) error {
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		links.Reply
	}
	out := []item{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	names := pluginLinkNames(state)
	for _, id := range linksOn(state, s) {
		i := item{ID: id, Name: cmp.Or(names[id], addonName(id))}
		r, err := linkStatus(ctx, state, s, id)
		if err != nil {
			r = links.Reply{State: "stopped", Error: err.Error()}
		}
		i.Reply = r
		out = append(out, i)
	}
	return output(map[string]any{"links": out})
}

// linkServer answers the contract in a link's own program.
type linkServer struct {
	part linkPart
	env  *agentEnv
}

func (l linkServer) call(req links.Request) linkCall {
	c := linkCall{state: l.env.state, store: l.env.store, id: l.env.id, options: req.Options}
	if req.Network != "" {
		c.network = func() (string, error) { return req.Network, nil }
	}
	return c
}

func failed(err error) links.Reply {
	return links.Reply{Error: err.Error(), NetworkChanged: errors.Is(err, links.ErrNetworkChanged)}
}

func (l linkServer) Status(ctx context.Context) links.Reply {
	return l.part.status(ctx, l.call(links.Request{}))
}

func (l linkServer) Probe(ctx context.Context, req links.Request) links.Reply {
	p, err := l.part.open(ctx, l.call(req))
	if err != nil {
		return failed(err)
	}
	c, err := p.Probe(ctx, transport.Candidate{DeviceID: req.Peer, Endpoint: req.Endpoint})
	if err != nil {
		return failed(err)
	}
	r := links.Reply{Path: c.PathKind, Relay: c.Relay, Direct: c.Direct, RTTMillis: float64(c.RTT) / float64(time.Millisecond)}
	if c.Endpoint != req.Endpoint {
		r.Endpoint = c.Endpoint
	}
	return r
}

func (l linkServer) Online(ctx context.Context, req links.Request) links.Reply {
	p, err := l.part.open(ctx, l.call(req))
	if err != nil {
		return failed(err)
	}
	return links.Reply{Online: peerOnline(ctx, p, req.Peer)}
}

func (l linkServer) Dial(ctx context.Context, req links.Request) (net.Conn, links.Reply) {
	p, err := l.part.open(ctx, l.call(req))
	if err != nil {
		return nil, failed(err)
	}
	c, err := p.Dial(ctx, transport.Candidate{DeviceID: req.Peer, Endpoint: req.Endpoint})
	if err != nil {
		return nil, failed(err)
	}
	m, _ := c.(interface{ Meter() *netstats.Meter })
	return c, links.Reply{Counted: m != nil && m.Meter().Inner()}
}

// peerOnline reports whether the link reaches the device without waking it up.
func peerOnline(ctx context.Context, p transport.Provider, peer string) bool {
	o, ok := p.(interface {
		Online(ctx context.Context, peer string) bool
	})
	return ok && o.Online(ctx, peer)
}

// linkConn is a connection a link handed over.
type linkConn struct {
	net.Conn
	tags []string
}

// linkQueue feeds the connections of all links to one peer server.
type linkQueue struct{ *links.Queue }

func (q linkQueue) deliver(c net.Conn, in links.Incoming) {
	if in.Link != "tailnet" {
		in.Tags = nil // only Covey's own Tailscale link verifies them
	}
	conn := agentActivity.conn(&linkConn{Conn: c, tags: in.Tags})
	if netstats.MeterOf(c) == nil {
		k := netstats.Key{Transport: in.Link}
		if in.Counted {
			k.Link, k.Inner = in.Link, true
		}
		conn = netstats.Wrap(conn, k)
	}
	q.Put(conn)
}

func (linkQueue) tags(_ context.Context, c net.Conn) []string {
	if a, ok := c.(*activityConn); ok {
		c = a.Conn
	}
	if l, ok := c.(*linkConn); ok {
		return l.tags
	}
	return nil
}

// serve runs the peer server for connections from links: the ones built in put theirs in the
// queue, programs and plugins connect to the private socket.
func (q linkQueue) serve(ctx context.Context, state string, s *storage.Store, srv *server.Server) {
	go func() { _ = srv.ServeWithTailnetTags(ctx, q, q.tags) }()
	ln, err := privateSocket(linkIncomingPath(state))
	if err != nil {
		fmt.Fprintln(os.Stderr, "links cannot hand over connections:", err)
		return
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	for {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			c, in, err := links.AcceptIncoming(raw)
			if err != nil {
				return
			}
			if !linkOn(state, s, in.Link) {
				c.Close()
				return
			}
			q.deliver(c, in)
		}()
	}
}

// programJSON runs a command of an add-on's program with in as its input and reads its answer.
func programJSON(ctx context.Context, state, id string, in, out any, args ...string) error {
	cmd, err := programCommand(ctx, state, id, args...)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stdin, cmd.Stderr = strings.NewReader(string(raw)), &stderr
	raw, err = cmd.Output()
	if err != nil {
		var said struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(stderr.String()), &said) == nil && said.Message != "" {
			return errors.New(said.Message)
		}
		return fmt.Errorf("%s: %w", addonName(id), err)
	}
	return json.Unmarshal(raw, out)
}
