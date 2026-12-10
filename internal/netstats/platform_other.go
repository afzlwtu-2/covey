//go:build !linux

// Platforms other than Linux and Android: net.Interfaces only, and /proc/uptime for the boot time.
package netstats

import (
	"net/netip"
	"time"
)

func fallbackLinks() map[netip.Addr]string { return nil }

func uptime() (time.Duration, bool) { return 0, false }
