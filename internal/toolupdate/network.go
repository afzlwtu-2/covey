// Whether this device's internet is unmetered: the owner's list of free Wi-Fi networks when set, else the system's own metered flag (NetworkManager on Linux, Android's default network).
package toolupdate

import "slices"

// Network is this device's default network as far as updates care.
type Network struct {
	Online  bool   `json:"online"`
	Metered bool   `json:"metered"`
	WiFi    bool   `json:"wifi,omitempty"`
	SSID    string `json:"ssid,omitempty"`
	Device  string `json:"device,omitempty"`
	Source  string `json:"source"` // networkmanager, android, unknown
}

// CurrentNetwork returns this device's live default network as seen by Covey.
func CurrentNetwork(state string) Network { return networkFromState(state) }

// Free reports whether downloads cost nothing here. With free Wi-Fi names set, only those
// networks count (when the system tells the name; Android does not without location access,
// and then its own metered flag decides); otherwise the system's flag does. Unknown is metered.
func (n Network) Free(s Settings) bool {
	if !n.Online {
		return false
	}
	if len(s.FreeWiFi) > 0 && n.SSID != "" {
		return n.WiFi && slices.Contains(s.FreeWiFi, n.SSID)
	}
	if len(s.FreeWiFi) > 0 && !n.WiFi {
		return false // a wired link or a USB tether is not one of the listed networks
	}
	return !n.Metered
}

// Why says in a few words why the network counts as free or not.
func (n Network) Why(s Settings) string {
	switch {
	case !n.Online:
		return "offline"
	case n.Free(s) && n.SSID != "":
		return "unmetered Wi-Fi " + n.SSID
	case n.Free(s):
		return "unmetered network"
	case len(s.FreeWiFi) > 0 && n.SSID != "":
		return "Wi-Fi " + n.SSID + " is not on the free list"
	case n.WiFi:
		return "metered Wi-Fi"
	}
	return "metered network"
}

// NetworkPolicy returns this device's current network, saved settings, whether downloads are
// free right now, and a plain-language reason.
func NetworkPolicy(state string) (Network, Settings, bool, string) {
	n := networkFromState(state)
	s := (&Manager{State: state}).Settings()
	return n, s, n.Free(s), n.Why(s)
}

// MeteredNow reports whether this device's network costs data now, decided as for updates
// (the owner's free Wi-Fi list, else the system's flag), and why in a few words. Offline is
// not metered: nothing can be spent.
func MeteredNow(state string) (bool, string) {
	n, _, free, why := NetworkPolicy(state)
	return n.Online && !free, why
}
