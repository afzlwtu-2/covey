// Live LAN: the agent publishes its current interface and address so commands started earlier (terminal reconnects, transfers) follow a network change.
package main

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"covey/internal/netgw"
)

// liveLANName is written by the agent each time it binds its LAN listener.
const liveLANName = "lan-live.json"

type liveLAN struct {
	Interface string `json:"interface"`
	CIDR      string `json:"cidr"`
}

var (
	lanHooksMu sync.Mutex
	lanHooks   []func(liveLAN)
	lanLast    liveLAN
)

// onLANChange runs fn in this process each time the agent moves to another LAN.
func onLANChange(fn func(liveLAN)) {
	lanHooksMu.Lock()
	lanHooks = append(lanHooks, fn)
	lanHooksMu.Unlock()
}

// writeLiveLAN records the agent's current LAN; a loopback-only agent removes the record.
func writeLiveLAN(state, iface, cidr string) {
	lanHooksMu.Lock()
	now, prev := liveLAN{Interface: iface, CIDR: cidr}, lanLast
	lanLast = now
	lanHooksMu.Unlock()
	if prev != (liveLAN{}) && prev != now {
		lanChanged(now)
	}
	path := filepath.Join(state, liveLANName)
	p, err := netip.ParsePrefix(cidr)
	if err != nil || p.Addr().IsLoopback() || iface == "" {
		_ = os.Remove(path)
		return
	}
	data, _ := json.Marshal(liveLAN{Interface: iface, CIDR: cidr})
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func lanChanged(now liveLAN) {
	netgw.DefaultSwitcher.NotifyNetworkChange()
	lanHooksMu.Lock()
	hooks := append([]func(liveLAN){}, lanHooks...)
	lanHooksMu.Unlock()
	for _, fn := range hooks {
		go fn(now)
	}
}

func readLiveLAN(state string) (liveLAN, bool) {
	var l liveLAN
	data, err := os.ReadFile(filepath.Join(state, liveLANName))
	if err != nil || json.Unmarshal(data, &l) != nil || l.Interface == "" || l.CIDR == "" {
		return liveLAN{}, false
	}
	return l, true
}

// addressHere reports whether this device still holds addr: binding to an address the
// device no longer has fails. It needs no interface enumeration, which Android blocks.
func addressHere(addr netip.Addr) bool {
	if addr.IsLoopback() || addr.IsUnspecified() {
		return true
	}
	c, err := net.ListenPacket("udp4", net.JoinHostPort(addr.String(), "0"))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// currentLAN returns iface/cidr unchanged while this device still has that address.
// After a network change (Wi-Fi to a hotspot, a new DHCP lease) it returns the network
// the agent is on now, which the agent already chose under the LAN policy; on desktop
// Linux, without an agent record, it re-reads the same interface's address.
func currentLAN(state, iface, cidr string) (string, string) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || addressHere(p.Addr()) {
		return iface, cidr
	}
	if l, ok := readLiveLAN(state); ok {
		if lp, err := netip.ParsePrefix(l.CIDR); err == nil && addressHere(lp.Addr()) {
			return l.Interface, l.CIDR
		}
	}
	if runtime.GOOS != "android" && iface != "" {
		if ni, nc, err := resolveInterfaceCIDR(iface); err == nil && ni == iface {
			return ni, nc
		}
	}
	return iface, cidr
}
