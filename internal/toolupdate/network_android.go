//go:build android

// Reads the default network the app publishes (STATE/metered.json, NetworkState.kt): Android's own metered flag.
package toolupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func networkFromState(state string) Network {
	n := Network{Source: "android", Metered: true}
	b, err := os.ReadFile(filepath.Join(state, "metered.json"))
	if err != nil {
		n.Source = "unknown"
		return n
	}
	var raw struct {
		Online, Metered, WiFi, Ethernet bool
	}
	if json.Unmarshal(b, &raw) != nil {
		n.Source = "unknown"
		return n
	}
	n.Online, n.Metered, n.WiFi = raw.Online, raw.Metered, raw.WiFi
	return n
}
