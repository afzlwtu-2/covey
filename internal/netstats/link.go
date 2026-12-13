// Finds the network link (interface name) a connection uses, from its local address.
package netstats

import (
	gwsocket "covey/internal/netgw/socket"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// LinkLoopback is the link of loopback connections, which are never counted.
const LinkLoopback = "loopback"

// LinkUnknown is used when no interface carries the address (it went away, or the platform
// hides interfaces).
const LinkUnknown = "unknown"

var links struct {
	sync.Mutex
	at   time.Time
	byIP map[netip.Addr]string
}

// LinkOf returns the interface name that owns addr's IP.
func LinkOf(addr net.Addr) string {
	var ip netip.Addr
	switch a := addr.(type) {
	case *net.TCPAddr:
		ip, _ = netip.AddrFromSlice(a.IP)
	case *net.UDPAddr:
		ip, _ = netip.AddrFromSlice(a.IP)
	default:
		if addr == nil {
			return LinkUnknown
		}
		if ap, err := netip.ParseAddrPort(addr.String()); err == nil {
			ip = ap.Addr()
		}
	}
	return linkOfIP(ip.Unmap())
}

func linkOfIP(ip netip.Addr) string {
	if !ip.IsValid() {
		return LinkUnknown
	}
	if ip.IsLoopback() {
		return LinkLoopback
	}
	links.Lock()
	defer links.Unlock()
	if name, ok := links.byIP[ip]; ok && time.Since(links.at) < 30*time.Second {
		return name
	}
	if time.Since(links.at) > 2*time.Second {
		links.byIP = map[netip.Addr]string{}
		links.at = time.Now()
		ifaces, err := net.Interfaces()
		if err != nil {
			// Android refuses netlink to apps.
			for ip, name := range fallbackLinks() {
				links.byIP[ip] = name
			}
		}
		if err == nil {
			for _, ifc := range ifaces {
				addrs, err := ifc.Addrs()
				if err != nil {
					continue
				}
				for _, a := range addrs {
					if p, err := netip.ParsePrefix(a.String()); err == nil {
						links.byIP[p.Addr().Unmap()] = ifc.Name
					}
				}
			}
		}
	}
	if name, ok := links.byIP[ip]; ok {
		return name
	}
	return LinkUnknown
}

// DefaultLink is the interface the system would use to reach the internet now. It sends
// nothing: connecting a UDP socket only asks the routing table.
func DefaultLink() string {
	c, err := gwsocket.DialTimeout("udp4", "192.0.2.1:9", 0)
	if err != nil {
		c, err = gwsocket.DialTimeout("udp6", "[2001:db8::1]:9", 0)
		if err != nil {
			return LinkUnknown
		}
	}
	defer c.Close()
	return LinkOf(c.LocalAddr())
}

// transportOfLink guesses the transport of a socket on an overlay interface.
func transportOfLink(link string) string {
	switch {
	case strings.HasPrefix(link, "tailscale"):
		return TransportTailnet
	case strings.HasPrefix(link, "wg"), strings.HasPrefix(link, "covey-wg"):
		return TransportWireGuard
	}
	return TransportLAN
}

// Addresses lists this device's addresses by interface and how they were read: "netlink"
// (Go's net.Interfaces) or "ioctl" (SIOCGIFCONF and /proc/net/if_inet6, which Android
// leaves open to apps when it refuses netlink).
func Addresses() (map[string][]netip.Addr, string) {
	out := map[string][]netip.Addr{}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, ifc := range ifaces {
			addrs, err := ifc.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				if p, err := netip.ParsePrefix(a.String()); err == nil {
					out[ifc.Name] = append(out[ifc.Name], p.Addr().Unmap())
				}
			}
		}
		return out, "netlink"
	}
	for ip, name := range fallbackLinks() {
		out[name] = append(out[name], ip)
	}
	return out, "ioctl"
}
