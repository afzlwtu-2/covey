// `covey doctor [PEER] [--speed SECONDS] [--relay] [--json]`: interfaces (read without netlink
// where Android refuses it), the agent's LAN and advertised endpoint, Wi-Fi power saving, relay
// DNS (live and cached), and per paired device its saved addresses, whether it answers on this
// LAN, its recorded links checked for liveness, and an optional LAN throughput probe.
package main

import (
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/discovery"
	"covey/internal/netgw"
	"covey/internal/netstats"
	"covey/internal/peerlink"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/internal/transport/direct"
	"covey/internal/transport/relay"
	"covey/protocol"
)

type doctorRelay struct {
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	DNS      string   `json:"dns"` // ok, or the lookup error
	IPs      []string `json:"ips,omitempty"`
	Cached   []string `json:"cached,omitempty"`
	CachedAt string   `json:"cached_at,omitempty"`
	TCP      string   `json:"tcp,omitempty"` // ok · N ms, or the error (only with --relay)
}

type doctorPeer struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	SSH            string            `json:"ssh,omitempty"`
	SavedHere      []string          `json:"saved_on_this_lan,omitempty"`
	SavedElsewhere int               `json:"saved_on_other_networks"`
	LAN            string            `json:"lan"` // the endpoint that answered, or why none did
	LANMillis      int64             `json:"lan_ms,omitempty"`
	Links          map[string]string `json:"links,omitempty"`
	Blocked        []string          `json:"blocked_outbound,omitempty"`
	Speed          string            `json:"speed,omitempty"`
	Relay          string            `json:"relay,omitempty"`
}

type doctorReport struct {
	Time       string              `json:"time"`
	Device     string              `json:"device"`
	OS         string              `json:"os"`
	Version    string              `json:"version"`
	Interfaces map[string][]string `json:"interfaces"`
	Enumerated string              `json:"enumerated_by"`
	LAN        string              `json:"lan"`
	Listening  string              `json:"listening,omitempty"`
	Gateway    string              `json:"gateway,omitempty"`
	PowerSave  string              `json:"wifi_power_save,omitempty"`
	Relays     []doctorRelay       `json:"relays,omitempty"`
	Peers      []doctorPeer        `json:"devices"`
	Warnings   []string            `json:"warnings,omitempty"`
}

func doctorCommand(s *storage.Store, id *auth.Identity, state string, args []string) error {
	var only string
	speed := 0
	asJSON, viaRelay := false, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--relay":
			viaRelay = true
		case "--speed":
			if i+1 >= len(args) {
				return errors.New("--speed needs seconds (1–15)")
			}
			v, err := strconv.Atoi(args[i+1])
			if err != nil || v < 1 || v > 15 {
				return errors.New("--speed needs seconds (1–15)")
			}
			speed = v
			i++
		default:
			if strings.HasPrefix(args[i], "-") || only != "" {
				return errors.New("doctor [PEER] [--speed SECONDS] [--relay] [--json]")
			}
			only = args[i]
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	rep := doctorReport{Time: time.Now().UTC().Format(time.RFC3339), Device: id.Name, OS: runtime.GOOS, Version: protocol.AppVersion,
		Interfaces: map[string][]string{}}

	addrs, how := netstats.Addresses()
	rep.Enumerated = how
	for name, list := range addrs {
		for _, a := range list {
			if a.Is4() && !a.IsLoopback() {
				rep.Interfaces[name] = append(rep.Interfaces[name], a.String())
			}
		}
	}

	iface, cidr := agentLANContext(state)
	if iface == "" {
		if l, ok := readLiveLAN(state); ok {
			iface, cidr = l.Interface, l.CIDR
		}
	}
	var lanProv *direct.Provider
	if iface == "" {
		rep.LAN = "none (no running agent with a LAN)"
		rep.Warnings = append(rep.Warnings, "The Covey agent is not serving a LAN: other devices can reach it only over a relay or overlay.")
	} else if dp, err := direct.NewCIDR(iface, cidr); err != nil {
		rep.LAN = iface + " " + cidr + " (" + err.Error() + ")"
	} else {
		lanProv = dp
		lanProv.Discovery = func(dctx context.Context) ([]transport.Candidate, error) { return discovery.Browse(dctx, dp) }
		rep.LAN = iface + " " + dp.Prefix.String() + " (this device " + dp.Address.String() + ")"
		if gw := lanGateway(state, iface); gw.IsValid() {
			rep.Gateway = gw.String()
		}
		rep.PowerSave = wifiPowerSave(iface)
		if rep.PowerSave == "on" {
			rep.Warnings = append(rep.Warnings, "Wi-Fi power saving is on for "+iface+
				": replies wait for the radio to wake (measured 0.4–2.3 s round trips and 2–5× slower transfers on a phone hotspot). Turn it off for this network: nmcli connection modify <name> 802-11-wireless.powersave 2")
		}
	}
	if st, ok := runningAgentStatus(state); ok {
		rep.Listening = st.Endpoint
		if !st.Discovery {
			rep.Warnings = append(rep.Warnings, "mDNS advertising is off on the agent; other devices must use a saved address or the gateway.")
		}
	}

	rep.Relays = doctorRelays(ctx, s, viaRelay)
	offline := len(rep.Relays) > 0
	for _, r := range rep.Relays {
		offline = offline && r.DNS != "ok" && len(r.Cached) == 0
	}
	if offline {
		rep.Warnings = append(rep.Warnings, "No internet on this network: no relay name resolves and none is cached, so only direct routes can work.")
	}

	peers, err := s.Peers()
	if err != nil {
		return err
	}
	for _, p := range peers {
		if p.Status != "paired" {
			continue
		}
		names := peerSSHNames(s, p)
		if only != "" && !strings.EqualFold(only, p.ID) && !strings.EqualFold(only, names.SSHName) &&
			!strings.EqualFold(only, p.Name) && !strings.HasPrefix(p.ID, strings.ToLower(only)) {
			continue
		}
		rep.Peers = append(rep.Peers, doctorPeerCheck(ctx, s, id, state, p, names.SSHName, lanProv, speed, viaRelay))
	}
	sort.Slice(rep.Peers, func(i, j int) bool { return rep.Peers[i].Name < rep.Peers[j].Name })
	if only != "" && len(rep.Peers) == 0 {
		return fmt.Errorf("no paired device matches %q", only)
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printDoctor(os.Stdout, rep)
	return nil
}

// wifiPowerSave reads power saving on a Wi-Fi interface with `iw` ("" when unknown).
func wifiPowerSave(iface string) string {
	if _, err := os.Stat("/sys/class/net/" + iface + "/wireless"); err != nil {
		return ""
	}
	out, err := exec.Command("iw", "dev", iface, "get", "power_save").Output()
	if err != nil {
		return ""
	}
	switch {
	case strings.Contains(string(out), ": on"):
		return "on"
	case strings.Contains(string(out), ": off"):
		return "off"
	}
	return ""
}

func doctorRelays(ctx context.Context, s *storage.Store, dial bool) []doctorRelay {
	cfg, err := s.RelaySettings(ctx)
	if err != nil || !cfg.Enabled || len(cfg.Relays) == 0 {
		return nil
	}
	var out []doctorRelay
	for _, r := range cfg.Relays {
		u, err := url.Parse(r.URL)
		if err != nil || u.Hostname() == "" {
			continue
		}
		d := doctorRelay{Name: r.Name, Host: u.Hostname()}
		port := u.Port()
		if port == "" {
			port = "80"
			if u.Scheme == "wss" {
				port = "443"
			}
		}
		if e, ok := readRelayDNS(s, d.Host); ok {
			d.Cached = e.IPs
			d.CachedAt = time.Unix(e.Resolved, 0).UTC().Format(time.RFC3339)
		}
		if ip := net.ParseIP(d.Host); ip != nil {
			d.DNS, d.IPs = "ok", []string{d.Host}
		} else {
			lctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			ips, err := gwsocket.LookupIPAddr(lctx, d.Host)
			cancel()
			if err != nil {
				d.DNS = err.Error()
			} else {
				d.DNS = "ok"
				for _, ip := range ips {
					d.IPs = append(d.IPs, ip.IP.String())
				}
				storeDNSCache{s}.Save(d.Host, ips)
			}
		}
		if dial {
			targets := d.IPs
			if len(targets) == 0 {
				targets = d.Cached
			}
			d.TCP = "no address"
			for _, ip := range targets {
				start := time.Now()
				c, err := (&gwsocket.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(ip, port))
				if err == nil {
					c.Close()
					d.TCP = fmt.Sprintf("ok · %d ms", time.Since(start).Milliseconds())
					break
				}
				d.TCP = shortReason(err)
			}
		}
		out = append(out, d)
	}
	return out
}

func doctorPeerCheck(ctx context.Context, s *storage.Store, id *auth.Identity, state string, p storage.Peer, sshName string,
	lanProv *direct.Provider, speed int, viaRelay bool) doctorPeer {
	d := doctorPeer{ID: p.ID, Name: protocol.DeviceDisplayName(p.Name), SSH: sshName}
	for _, feature := range netgw.Features() {
		if blocked, err := s.OutboundBlocked(ctx, p.ID, feature); err == nil && blocked {
			d.Blocked = append(d.Blocked, feature)
			if feature == netgw.All {
				d.LAN = netgw.ErrBlocked.Error()
				return d
			}
		}
	}
	if recs, err := s.EndpointRecords(p.ID); err == nil {
		for _, r := range recs {
			if lanProv != nil && lanProv.Check(r.Endpoint) == nil {
				d.SavedHere = append(d.SavedHere, r.Endpoint)
			} else {
				d.SavedElsewhere++
			}
		}
	}
	var lanPrefix netip.Prefix
	if lanProv != nil {
		lanPrefix = lanProv.Prefix
		var explicit []string
		if conn, err := s.Connection(p.ID, nil); err == nil {
			explicit = append(explicit, conn.LanEndpoint)
		}
		start := time.Now()
		cl, ep, err := raceLAN(ctx, s, p.ID, state, lanProv, explicit, func(ctx context.Context, c transport.Candidate) (*client.Client, error) {
			cl := client.New(id, s, lanProv, c)
			var dev protocol.Device
			if err := cl.JSON(ctx, "/v1/device", nil, &dev); err != nil {
				cl.Close()
				return nil, err
			}
			if dev.ID != p.ID {
				cl.Close()
				return nil, errors.New("authenticated identity mismatch")
			}
			return cl, nil
		})
		if err != nil {
			d.LAN = err.Error()
		} else {
			d.LAN = ep
			d.LANMillis = time.Since(start).Milliseconds()
			if speed > 0 {
				if st, err := cl.SpeedTest(ctx, speed); err != nil {
					d.Speed = "failed: " + err.Error()
				} else {
					d.Speed = fmt.Sprintf("%.2f MiB/s over LAN (%.1f MiB in %.1f s)", st.MiBPerSecond, st.MiB, st.Seconds)
				}
			}
			cl.Close()
		}
	} else {
		d.LAN = "no LAN on this device"
	}
	if links, err := peerlink.Read(state, p.ID, time.Now()); err == nil && len(links) > 0 {
		d.Links = map[string]string{}
		for svc, l := range peerlink.Verify(ctx, links, lanPrefix, peerlink.TCPProbe) {
			d.Links[svc] = l.Label + " (" + l.Live + "): " + l.Detail
		}
	}
	if viaRelay {
		d.Relay = doctorRelayDevice(ctx, s, id, p.ID)
	}
	return d
}

// doctorRelayDevice checks the device through covey-relay with one authenticated request.
func doctorRelayDevice(ctx context.Context, s *storage.Store, id *auth.Identity, peer string) string {
	rp, ok := relayProvider(s, id)
	if !ok {
		return "relay not set up"
	}
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	start := time.Now()
	cl := client.New(id, s, rp, transport.Candidate{DeviceID: peer, Endpoint: relay.EndpointHost, Transport: relay.ID})
	defer cl.Close()
	var dev protocol.Device
	if err := cl.JSON(rctx, "/v1/device", nil, &dev); err != nil {
		return "failed: " + err.Error()
	}
	return fmt.Sprintf("ok · %d ms", time.Since(start).Milliseconds())
}

func printDoctor(w io.Writer, r doctorReport) {
	fmt.Fprintf(w, "Covey doctor · %s · %s (%s, %s)\n\n", r.Time, r.Device, r.OS, r.Version)
	var names []string
	for n := range r.Interfaces {
		names = append(names, n)
	}
	sort.Strings(names)
	var parts []string
	for _, n := range names {
		parts = append(parts, n+" "+strings.Join(r.Interfaces[n], ","))
	}
	fmt.Fprintf(w, "Interfaces (%s): %s\n", r.Enumerated, strings.Join(parts, " · "))
	fmt.Fprintf(w, "LAN: %s\n", r.LAN)
	if r.Listening != "" {
		fmt.Fprintf(w, "Agent listens on: %s\n", r.Listening)
	}
	if r.Gateway != "" {
		fmt.Fprintf(w, "Gateway: %s\n", r.Gateway)
	}
	if r.PowerSave != "" {
		fmt.Fprintf(w, "Wi-Fi power saving: %s\n", r.PowerSave)
	}
	if len(r.Relays) > 0 {
		fmt.Fprintln(w, "\nRelays:")
		for _, x := range r.Relays {
			line := fmt.Sprintf("  %s (%s): DNS %s", x.Name, x.Host, x.DNS)
			if len(x.IPs) > 0 {
				line += " → " + strings.Join(x.IPs, ", ")
			}
			if len(x.Cached) > 0 {
				line += " · cached " + strings.Join(x.Cached, ", ") + " (" + x.CachedAt + ")"
			}
			if x.TCP != "" {
				line += " · TCP " + x.TCP
			}
			fmt.Fprintln(w, line)
		}
	}
	fmt.Fprintln(w, "\nDevices:")
	for _, p := range r.Peers {
		title := p.Name
		if p.SSH != "" {
			title += " (ssh " + p.SSH + ")"
		}
		fmt.Fprintf(w, "  %s\n", title)
		if len(p.Blocked) > 0 {
			fmt.Fprintf(w, "    Outbound blocked: %s\n", strings.Join(p.Blocked, ", "))
		}
		if p.LANMillis > 0 {
			fmt.Fprintf(w, "    LAN: answers at %s · %d ms\n", p.LAN, p.LANMillis)
		} else {
			fmt.Fprintf(w, "    LAN: %s\n", p.LAN)
		}
		fmt.Fprintf(w, "    Saved addresses: %d on this LAN %v, %d on other networks\n", len(p.SavedHere), p.SavedHere, p.SavedElsewhere)
		var svcs []string
		for svc := range p.Links {
			svcs = append(svcs, svc)
		}
		sort.Strings(svcs)
		for _, svc := range svcs {
			fmt.Fprintf(w, "    %s: %s\n", svc, p.Links[svc])
		}
		if p.Speed != "" {
			fmt.Fprintf(w, "    Speed: %s\n", p.Speed)
		}
		if p.Relay != "" {
			fmt.Fprintf(w, "    Relay: %s\n", p.Relay)
		}
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, x := range r.Warnings {
			fmt.Fprintln(w, "  - "+x)
		}
	}
}
