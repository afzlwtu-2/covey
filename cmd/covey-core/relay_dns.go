// Keeps each relay host's last resolved addresses in the state database, so a short-lived
// command (every `ssh NAME`) on a network whose DNS fails still reaches a relay by address.
package main

import (
	"encoding/json"
	"net"
	"slices"
	"strings"
	"time"

	"covey/internal/storage"
)

const relayDNSPrefix = "relay-dns."

// relayDNSEntry is one host's addresses and when they were resolved.
type relayDNSEntry struct {
	IPs      []string `json:"ips"`
	Resolved int64    `json:"resolved"`
}

// storeDNSCache implements relay.DNSCache on the preferences table.
type storeDNSCache struct{ s *storage.Store }

func (c storeDNSCache) Load(host string) []net.IPAddr {
	e, ok := readRelayDNS(c.s, host)
	if !ok {
		return nil
	}
	var out []net.IPAddr
	for _, v := range e.IPs {
		if ip := net.ParseIP(v); ip != nil {
			out = append(out, net.IPAddr{IP: ip})
		}
	}
	return out
}

func (c storeDNSCache) Save(host string, ips []net.IPAddr) {
	var list []string
	for _, ip := range ips {
		list = append(list, ip.IP.String())
	}
	slices.Sort(list)
	if old, ok := readRelayDNS(c.s, host); ok && slices.Equal(old.IPs, list) &&
		time.Since(time.Unix(old.Resolved, 0)) < time.Hour {
		return // unchanged and recent: no write per dial
	}
	data, err := json.Marshal(relayDNSEntry{IPs: list, Resolved: time.Now().Unix()})
	if err == nil {
		_ = c.s.SetPreference(relayDNSPrefix+strings.ToLower(host), string(data))
	}
}

func readRelayDNS(s *storage.Store, host string) (relayDNSEntry, bool) {
	raw, ok, err := s.Preference(relayDNSPrefix + strings.ToLower(host))
	if err != nil || !ok {
		return relayDNSEntry{}, false
	}
	var e relayDNSEntry
	if json.Unmarshal([]byte(raw), &e) != nil || len(e.IPs) == 0 {
		return relayDNSEntry{}, false
	}
	return e, true
}
