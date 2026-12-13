// Receives the Android app's approved LAN selection without restarting agent chats.
package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"covey/internal/platform"
)

type androidAgentRoute struct {
	Interface string `json:"interface"`
	CIDR      string `json:"cidr"`
	Kind      string `json:"kind"`
	Handle    string `json:"handle"`
	Selection string `json:"selection"`
	// Gateway is the link's default gateway as Android reports it (empty on a link this
	// phone hosts); apps cannot read /proc/net/route or netlink.
	Gateway string `json:"gateway,omitempty"`
}

func readAndroidAgentRoute(state string) (androidAgentRoute, error) {
	b, err := os.ReadFile(filepath.Join(state, "android-agent-route.json"))
	if err != nil {
		return androidAgentRoute{}, err
	}
	var route androidAgentRoute
	if err := json.Unmarshal(b, &route); err != nil {
		return androidAgentRoute{}, err
	}
	if route.Selection == "" || route.Interface == "" || route.CIDR == "" {
		return androidAgentRoute{}, errors.New("incomplete Android network selection")
	}
	return route, nil
}

func (route androidAgentRoute) useNetwork() error {
	if err := platform.RebindNetwork(route.Handle); err != nil {
		return err
	}
	return errors.Join(
		os.Setenv("COVEY_SYNC_INTERFACE", route.Interface),
		os.Setenv("COVEY_SYNC_CIDR", route.CIDR),
		os.Setenv("COVEY_SYNC_KIND", route.Kind),
	)
}
