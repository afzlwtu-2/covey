// Package protocol defines the backwards-compatible Covey JSON wire schema.
package protocol

import (
	"strings"
	"time"
)

const Version = 1
const GoCoreVersion = "1.4.0"

// ManifestVersion 2 uses XXH64 (seed zero), matching xxhsum -H1.
const ManifestVersion = 2
const Service = "_covey._tcp"

// DeviceDisplayName expands a known factory model name without changing a device ID.
func DeviceDisplayName(name string) string {
	if strings.EqualFold(strings.TrimSpace(name), "V2427") {
		return "Vivo V50"
	}
	return name
}

type WifiLinkInfo struct {
	Interface    string `json:"interface,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Band         string `json:"band,omitempty"`
	Channel      int    `json:"channel,omitempty"`
	FrequencyMHz int    `json:"frequency_mhz,omitempty"`
	BandwidthMHz int    `json:"bandwidth_mhz,omitempty"`
	WifiStandard string `json:"wifi_standard,omitempty"`
	SSID         string `json:"ssid,omitempty"`
}

type BatteryStatus struct {
	Percent  int  `json:"percent"`
	Charging bool `json:"charging"`
	// Plugged is true while external power is connected, including when the
	// battery is full or held by a charge limit and not charging.
	Plugged bool `json:"plugged,omitempty"`
}

// DeviceKindServer is DeviceCapabilities.Kind for a server agent: a full Covey agent without a
// UI on an always-on machine, which may also run the relay. Apps label it "Server Agent".
const DeviceKindServer = "server"

type DeviceCapabilities struct {
	OS string `json:"os,omitempty"`
	// Kind is "" for an ordinary device or DeviceKindServer for a server agent.
	Kind               string   `json:"kind,omitempty"`
	Wifi5GHz           bool     `json:"wifi_5ghz,omitempty"`
	Wifi6              bool     `json:"wifi_6,omitempty"`
	Wifi6GHz           bool     `json:"wifi_6ghz,omitempty"`
	WifiDirect         bool     `json:"wifi_direct,omitempty"`
	WifiDirectGO       bool     `json:"wifi_direct_go,omitempty"`
	HotspotAP          bool     `json:"hotspot_ap,omitempty"`
	Hotspot5GHzAP      bool     `json:"hotspot_5ghz_ap,omitempty"`
	HotspotSTA         bool     `json:"hotspot_sta,omitempty"`
	USBAdb             bool     `json:"usb_adb,omitempty"`
	Usable5GHz         []int    `json:"usable_5ghz_channels,omitempty"`
	RegCountry         string   `json:"reg_country,omitempty"`
	Reg5GHzLimited     bool     `json:"reg_5ghz_limited,omitempty"`
	CanSetRegdom       bool     `json:"can_set_regdom,omitempty"`
	TailnetEndpoint    string   `json:"tailnet_endpoint,omitempty"`
	WireGuardEndpoints []string `json:"wireguard_endpoints,omitempty"`
	// Links are this device's addresses in links that plugins provide, by plugin.
	Links map[string][]string `json:"links,omitempty"`
	// LANEndpoints are this device's current direct listener addresses. Peers learn them
	// over an authenticated stream (for example through covey-relay) and use them only
	// if they fall inside their own local subnet.
	LANEndpoints []string       `json:"lan_endpoints,omitempty"`
	Link         *WifiLinkInfo  `json:"link,omitempty"`
	Battery      *BatteryStatus `json:"battery,omitempty"`
	// RelayFleet is the owner whose covey-relays this device uses; empty when it has
	// none. The owner offers its relays to an approved device that reports none.
	RelayFleet string `json:"relay_fleet,omitempty"`
	CheckedAt  int64  `json:"checked_at_utc,omitempty"`
}

type ConnectionPrepareRequest struct {
	OperationID  string `json:"operation_id,omitempty"`
	LeaseSeconds int    `json:"lease_seconds,omitempty"`
	Kind         string `json:"kind"` // adb_usb | hotspot | wifi_direct | wifi_join | link_status | restore
	Mode         string `json:"mode,omitempty"`
	SSID         string `json:"ssid,omitempty"`
	Passphrase   string `json:"passphrase,omitempty"`
	BSSID        string `json:"bssid,omitempty"`
	Band         string `json:"band,omitempty"` // 6ghz | 5ghz | 2ghz | auto
	Channel      int    `json:"channel,omitempty"`
	FrequencyMHz int    `json:"frequency_mhz,omitempty"`
	BandwidthMHz int    `json:"bandwidth_mhz,omitempty"`
	PeerIP       string `json:"peer_ip,omitempty"`
	PeerCIDR     string `json:"peer_cidr,omitempty"`
	Serial       string `json:"serial,omitempty"`
}

type ConnectionPrepareResult struct {
	OK                 bool                `json:"ok"`
	Kind               string              `json:"kind"`
	Transport          string              `json:"transport,omitempty"`
	Endpoint           string              `json:"endpoint,omitempty"`
	Interface          string              `json:"interface,omitempty"`
	IP                 string              `json:"ip,omitempty"`
	CIDR               string              `json:"cidr,omitempty"`
	SSID               string              `json:"ssid,omitempty"`
	Passphrase         string              `json:"passphrase,omitempty"`
	Band               string              `json:"band,omitempty"`
	Channel            int                 `json:"channel,omitempty"`
	FrequencyMHz       int                 `json:"frequency_mhz,omitempty"`
	BandwidthMHz       int                 `json:"bandwidth_mhz,omitempty"`
	WifiStandard       string              `json:"wifi_standard,omitempty"`
	Serial             string              `json:"serial,omitempty"`
	PreviousConnection string              `json:"previous_connection,omitempty"`
	Status             string              `json:"status,omitempty"`
	Message            string              `json:"message,omitempty"`
	Capabilities       *DeviceCapabilities `json:"capabilities,omitempty"`
}

type Device struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	// SSHName is the name this device asks paired devices to use for `ssh NAME`.
	SSHName string `json:"ssh_name,omitempty"`
	// SSHHostKey is the device's one SSH host key (authorized_keys form), the same on every
	// route (Covey's mTLS SSH, Tailscale SSH). It arrives over the pinned mTLS identity, so a
	// paired device can trust it without asking.
	SSHHostKey   string              `json:"ssh_host_key,omitempty"`
	Features     []string            `json:"features"`
	Capabilities *DeviceCapabilities `json:"capabilities,omitempty"`
	Software     *Software           `json:"software,omitempty"`
	// DesktopUnavailable says why this device cannot share its screen (for example, no
	// Wayland session), so a viewer explains the missing Remote desktop.
	DesktopUnavailable string `json:"desktop_unavailable,omitempty"`
}
type Invitation struct {
	Version         int       `json:"version"`
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Token           string    `json:"token"`
	Expires         time.Time `json:"expires"`
	LANEndpoint     string    `json:"lan_endpoint,omitempty"`
	TailnetEndpoint string    `json:"tailnet_endpoint,omitempty"`
	// Relay lets the invited device pair through the inviter's covey-relay servers.
	Relay *RelayInvite `json:"relay,omitempty"`
}

// RelayEndpoint is one covey-relay server; URL is plain ws:// and Fallback wss://.
type RelayEndpoint struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Fallback string `json:"fallback,omitempty"`
}

// RelayInvite carries the owner's relays and a short owner-signed join pass that lets
// the invited device dial only the owner until the pass expires.
type RelayInvite struct {
	Fleet    string          `json:"fleet"`
	Relays   []RelayEndpoint `json:"relays"`
	Grant    string          `json:"grant"`
	GrantSig string          `json:"grant_sig"`
}

// RelayOfferPath lets a relay owner give its relays to a device it already paired
// with outside a relay invitation, once the owner approved that device for relays.
const (
	RelayOfferPath    = "/v1/relay/offer"
	RelayOfferFeature = "relay-offer-v1"
)

// RelayOffer is sent by the owner device itself: Fleet must be the sender's ID.
type RelayOffer struct {
	Fleet  string          `json:"fleet"`
	Relays []RelayEndpoint `json:"relays"`
}

// RelayOfferResponse is "joined" (the device had no relays and now uses these),
// "updated" (same owner, relays added) or "already".
type RelayOfferResponse struct {
	Status string `json:"status"`
}
type PairRequest struct {
	Token string `json:"token"`
	Name  string `json:"name"`
}
type PairStatus struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Name   string `json:"name,omitempty"`
}

const TermuxFilesFeature = "termux-files-v1"

type VerifiedRemoval struct {
	Root     string   `json:"root"`
	Path     string   `json:"path"`
	XXH64    string   `json:"xxh64"`
	Excludes []string `json:"excludes,omitempty"`
}

type Root struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Writable bool   `json:"writable"`
	// Path is the folder's absolute path on the device, for a folder on its own disk, so a
	// path an agent printed there can be opened at the right place.
	Path string `json:"path,omitempty"`
}

const TerminalFilesFeature = "terminal-files-v1"
const TerminalFilesPath = "/v1/files/terminal"

type TerminalFolder struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

type TerminalFolders struct {
	Current *TerminalFolder  `json:"current,omitempty"`
	Folders []TerminalFolder `json:"folders"`
}
type Entry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Kind     string    `json:"kind"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}
type Listing struct {
	Entries []Entry `json:"entries"`
	Next    string  `json:"next,omitempty"`
}
type ManifestEntry struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	XXH64     string `json:"xxh64"`
	Directory bool   `json:"directory"`
}
type Manifest struct {
	Excludes []string        `json:"excludes,omitempty"`
	Version  int             `json:"version"`
	Root     string          `json:"root"`
	Path     string          `json:"path"`
	Entries  []ManifestEntry `json:"entries"`
	Bytes    int64           `json:"bytes"`
}
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

const MaxSharedTextBytes = 4096
const TextShareFeature = "quick-share-text-v1"

type TextShareRequest struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type TextShareMessage struct {
	ID           string `json:"id"`
	PeerID       string `json:"peer_id"`
	PeerName     string `json:"peer_name"`
	Text         string `json:"text"`
	ReceivedUnix int64  `json:"received_unix"` // milliseconds
}
