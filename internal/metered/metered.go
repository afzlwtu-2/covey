// Package metered tells whether this device's internet is unmetered: the owner's list of free Wi-Fi networks when set, else the system's own metered flag (NetworkManager on Linux, Android's default network).
package metered

import (
	"covey/internal/fileutil"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Network is this device's default network as far as downloads care.
type Network struct {
	Online  bool   `json:"online"`
	Metered bool   `json:"metered"`
	WiFi    bool   `json:"wifi,omitempty"`
	SSID    string `json:"ssid,omitempty"`
	Device  string `json:"device,omitempty"`
	Source  string `json:"source"` // networkmanager, android, unknown
}

// Current returns this device's live default network as seen by Covey.
func Current(state string) Network { return networkFromState(state) }

// Free reports whether downloads cost nothing here. With free Wi-Fi names set, only those
// networks count (when the system tells the name; Android does not without location access,
// and then its own metered flag decides); otherwise the system's flag does. Unknown is metered.
func (n Network) Free(freeWiFi []string) bool {
	if !n.Online {
		return false
	}
	if len(freeWiFi) > 0 && n.SSID != "" {
		return n.WiFi && slices.Contains(freeWiFi, n.SSID)
	}
	if len(freeWiFi) > 0 && !n.WiFi {
		return false // a wired link or a USB tether is not one of the listed networks
	}
	return !n.Metered
}

// Why says in a few words why the network counts as free or not.
func (n Network) Why(freeWiFi []string) string {
	switch {
	case !n.Online:
		return "offline"
	case n.Free(freeWiFi) && n.SSID != "":
		return "unmetered Wi-Fi " + n.SSID
	case n.Free(freeWiFi):
		return "unmetered network"
	case len(freeWiFi) > 0 && n.SSID != "":
		return "Wi-Fi " + n.SSID + " is not on the free list"
	case n.WiFi:
		return "metered Wi-Fi"
	}
	return "metered network"
}

// settingsPath is where the update settings live; the free Wi-Fi list is part of them.
func settingsPath(state string) string { return filepath.Join(state, "toolupdate", "settings.json") }

func readSettings(state string) (s struct {
	FreeWiFi []string `json:"free_wifi"`
	Updated  int64    `json:"free_wifi_updated"`
}) {
	if b, err := os.ReadFile(settingsPath(state)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// FreeWiFi reads the owner's list of free Wi-Fi networks (Networks → Links).
func FreeWiFi(state string) []string { return readSettings(state).FreeWiFi }

// FreeWiFiUpdated is when that list last changed (Unix ms), used for Hub sync.
func FreeWiFiUpdated(state string) int64 { return readSettings(state).Updated }

// CleanFreeWiFi trims, validates (1-64 chars), and deduplicates Wi-Fi SSID names.
func CleanFreeWiFi(list []string) ([]string, error) {
	var out []string
	for _, raw := range list {
		n := strings.TrimSpace(raw)
		if n == "" || len(n) > 64 {
			return nil, errors.New("a Wi-Fi name must be 1–64 characters")
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// WithFreeWiFi is the saved settings with another list; every other setting stays as it is.
func WithFreeWiFi(state string, names []string, now time.Time) map[string]any {
	all := map[string]any{}
	if b, err := os.ReadFile(settingsPath(state)); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	delete(all, "free_wifi")
	if len(names) > 0 {
		all["free_wifi"] = names
	}
	all["free_wifi_updated"] = now.UnixMilli()
	return all
}

// SaveFreeWiFi writes the list when no agent runs to take it.
func SaveFreeWiFi(state string, names []string, now time.Time) error {
	b, err := json.Marshal(WithFreeWiFi(state, names, now))
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(settingsPath(state)), 0o700); err != nil {
		return err
	}
	return fileutil.WriteAtomicSyncDir(settingsPath(state), b, 0o600)
}

// Now reports whether this device's network costs data now, decided as for updates (the
// owner's free Wi-Fi list, else the system's flag), and why in a few words. Offline is not
// metered: nothing can be spent.
func Now(state string) (bool, string) {
	n, free := Current(state), FreeWiFi(state)
	return n.Online && !n.Free(free), n.Why(free)
}
