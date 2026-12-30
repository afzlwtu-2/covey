// The device's network as updates see it, from the shared metered check.
package toolupdate

import "covey/internal/metered"

// Network is this device's default network.
type Network = metered.Network

// CurrentNetwork returns this device's live default network as seen by Covey.
func CurrentNetwork(state string) Network { return metered.Current(state) }

// NetworkPolicy returns this device's current network, saved settings, whether downloads are
// free right now, and a plain-language reason.
func NetworkPolicy(state string) (Network, Settings, bool, string) {
	n := metered.Current(state)
	s := (&Manager{State: state}).Settings()
	return n, s, n.Free(s.FreeWiFi), n.Why(s.FreeWiFi)
}
