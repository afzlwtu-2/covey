//go:build !linux

// Platforms other than Linux and Android list interfaces with net.Interfaces only.
package netstats

import "net/netip"

func fallbackLinks() map[netip.Addr]string { return nil }
