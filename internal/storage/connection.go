package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// RelayRouteEndpoint is the stand-in host every covey-relay route uses; the relay itself is chosen
// from the device's relay settings. internal/transport/relay.EndpointHost must stay equal.
const RelayRouteEndpoint = "relay.covey:443"

type Connection struct {
	Transport          string   `json:"transport"`
	PreferredTransport string   `json:"preferred_transport,omitempty"`
	PreferredLink      string   `json:"preferred_link,omitempty"`
	ActiveLink         string   `json:"active_link,omitempty"`
	Endpoint           string   `json:"endpoint,omitempty"`
	FallbackTransports []string `json:"fallback_transports"`
	LanEndpoint        string   `json:"lan_endpoint,omitempty"`
	TailnetEndpoint    string   `json:"tailnet_endpoint,omitempty"`
	AdbEndpoint        string   `json:"adb_endpoint,omitempty"`
	SshEndpoint        string   `json:"ssh_endpoint,omitempty"`
	WireGuardEndpoint  string   `json:"wireguard_endpoint,omitempty"`
	// Links are the device's addresses in links that plugins provide, by plugin.
	Links                  map[string]string `json:"links,omitempty"`
	LastMiBPerSecond       float64           `json:"last_mib_per_second,omitempty"`
	LastRateTransport      string            `json:"last_rate_transport,omitempty"`
	LastRateObservedAt     int64             `json:"last_rate_observed_at,omitempty"`
	LastHandshakeAt        int64             `json:"last_handshake_at,omitempty"`
	LastHandshakeTransport string            `json:"last_handshake_transport,omitempty"`
}

// LinkEndpoint is the device's saved address for a transport other than LAN.
func (c Connection) LinkEndpoint(transport string) string {
	ep := ""
	switch transport {
	case "adb":
		ep = c.AdbEndpoint
	case "ssh":
		ep = c.SshEndpoint
	case "wireguard":
		ep = c.WireGuardEndpoint
	case "tailnet":
		ep = c.TailnetEndpoint
	default:
		ep = c.Links[transport]
	}
	if ep == "" && c.Transport == transport {
		ep = c.Endpoint
	}
	return ep
}

var linkName = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)

// pluginLink reports whether transport can be a link that a plugin provides.
func pluginLink(transport string) bool {
	switch transport {
	case "auto", "lan", "direct", "tailnet", "tailscale", "wireguard", "relay", "adb", "ssh", "hotspot", "wifi_direct":
		return false
	}
	return linkName.MatchString(transport)
}

func validPluginEndpoint(ep string) bool {
	return ep != "" && len(ep) <= 255 && !strings.ContainsFunc(ep, unicode.IsControl)
}

type rateRecord struct {
	MiBPerSecond float64 `json:"mib_per_second"`
	Transport    string  `json:"transport"`
	ObservedAt   int64   `json:"observed_at"`
}

// PeerContact is verified connection history, independent of saved route preferences.
type PeerContact struct {
	OS        string `json:"os,omitempty"`
	Transport string `json:"transport"`
	At        int64  `json:"at"` // Unix milliseconds
}

func (s *Store) LastPeerContact(peer string) PeerContact {
	var raw string
	var contact PeerContact
	if s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", "contact."+peer).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), &contact)
	}
	return contact
}

// RecordPeerContact keeps the last authenticated route and retains a known OS
// when the authenticated operation was a stream without device metadata.
func (s *Store) RecordPeerContact(peer, transport, os string, at time.Time) {
	_, _ = s.DB.Exec(`
		INSERT INTO preferences(key,value)
		SELECT ?, json_object('transport', ?, 'os', ?, 'at', ?)
		WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status='paired')
		ON CONFLICT(key) DO UPDATE SET value=json_set(excluded.value, '$.os',
			COALESCE(NULLIF(json_extract(excluded.value, '$.os'), ''),
			         json_extract(preferences.value, '$.os'), ''))
		WHERE json_extract(excluded.value, '$.at') >= json_extract(preferences.value, '$.at')
	`, "contact."+peer, transport, os, at.UnixMilli(), peer)
}

const peerKindPrefix = "peer-kind."

// RecordPeerKind keeps the device kind a paired device last reported in its authenticated
// /v1/device answer (protocol.DeviceKindServer for a server agent); "" forgets it, so a
// device that stops being a server agent loses the label on its next answer.
func (s *Store) RecordPeerKind(peer, kind string) {
	if kind == "" {
		_, _ = s.DB.Exec("DELETE FROM preferences WHERE key=?", peerKindPrefix+peer)
		return
	}
	_, _ = s.DB.Exec(`
		INSERT INTO preferences(key,value)
		SELECT ?, ? WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status='paired')
		ON CONFLICT(key) DO UPDATE SET value=excluded.value
	`, peerKindPrefix+peer, kind, peer)
}

// PeerKind is the device kind RecordPeerKind kept for a paired device ("" when ordinary).
func (s *Store) PeerKind(peer string) string {
	var kind string
	_ = s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", peerKindPrefix+peer).Scan(&kind)
	return kind
}

// RecordHandshake records a successful authenticated connection without changing route preferences.
func (s *Store) RecordHandshake(peer string, at time.Time) {
	_, _ = s.DB.Exec(`
		INSERT INTO preferences(key,value)
		SELECT ?, ? WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status='paired')
		ON CONFLICT(key) DO UPDATE SET value=excluded.value
		WHERE CAST(excluded.value AS INTEGER) > CAST(preferences.value AS INTEGER)
	`, "handshake."+peer, at.Unix(), peer)
}

func (s *Store) RecordRate(peer, transportID string, mibPerSecond float64) error {
	if mibPerSecond <= 0 {
		return nil
	}
	b, err := json.Marshal(rateRecord{
		MiBPerSecond: mibPerSecond,
		Transport:    transportID,
		ObservedAt:   time.Now().Unix(),
	})
	if err != nil {
		return err
	}
	_, err = s.DB.Exec("INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", "rate."+peer, string(b))
	return err
}

func validLoopbackEndpoint(ep string) bool {
	if ep == "" {
		return true
	}
	host, port, err := net.SplitHostPort(ep)
	if err != nil || port == "" {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func validLanEndpoint(ep string) bool {
	if ep == "" {
		return true
	}
	host, port, err := net.SplitHostPort(ep)
	if err != nil || port == "" {
		return false
	}
	ip, ie := netip.ParseAddr(host)
	return ie == nil && ip.Is4() && ip.IsPrivate()
}

func validTailnetEndpoint(ep string) bool {
	host, port, err := net.SplitHostPort(ep)
	ip, ie := netip.ParseAddr(host)
	if err != nil || ie != nil || port != "8731" {
		return false
	}
	return netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip)
}

func validWireGuardEndpoint(ep string) bool {
	if ep == "" {
		return false
	}
	host, port, err := net.SplitHostPort(ep)
	if err != nil || port == "" {
		return false
	}
	ip, ie := netip.ParseAddr(host)
	return ie == nil && (ip.IsPrivate() || ip.IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd00::/8").Contains(ip))
}

// RecordVerifiedEndpoint remembers an authenticated automatic route without
// changing the user's preference, active route or bulk transfer consent.
func (s *Store) RecordVerifiedEndpoint(peer, transport, endpoint string) error {
	return s.recordEndpoint(peer, transport, endpoint, "paired")
}

// RecordPairingEndpoint retains the TLS-verified route for an outbound
// request while the other device is waiting for approval.
func (s *Store) RecordPairingEndpoint(peer, transport, endpoint string) error {
	return s.recordEndpoint(peer, transport, endpoint, "outbound")
}

func (s *Store) recordEndpoint(peer, transport, endpoint, status string) error {
	var field string
	switch {
	case transport == "lan" && endpoint != "" && validLanEndpoint(endpoint):
		field = "lan_endpoint"
	case transport == "tailnet" && validTailnetEndpoint(endpoint):
		field = "tailnet_endpoint"
	case transport == "wireguard" && validWireGuardEndpoint(endpoint):
		field = "wireguard_endpoint"
	case pluginLink(transport) && validPluginEndpoint(endpoint):
		_, err := s.DB.Exec(`
			INSERT INTO preferences(key,value)
			SELECT ?, json_object('transport','lan','preferred_transport','auto','links',json_object(?,?))
			WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status=?)
			ON CONFLICT(key) DO UPDATE SET value=json_patch(preferences.value,json_object('links',json_object(?,?)))
			WHERE COALESCE(json_extract(preferences.value,?), '') != ?
		`, "connection."+peer, transport, endpoint, peer, status, transport, endpoint, "$.links."+transport, endpoint)
		return err
	default:
		return nil
	}
	_, err := s.DB.Exec(`
		INSERT INTO preferences(key,value)
		SELECT ?, json_object('transport','lan','preferred_transport','auto',?,?)
		WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status=?)
		ON CONFLICT(key) DO UPDATE SET value=json_set(preferences.value,?,?)
		WHERE COALESCE(json_extract(preferences.value,?), '') != ?
	`, "connection."+peer, field, endpoint, peer, status, "$."+field, endpoint, "$."+field, endpoint)
	return err
}

func (s *Store) Connection(peer string, update *Connection) (Connection, error) {
	var out Connection
	out.Transport, out.PreferredTransport = "lan", "auto"
	p, err := s.Peer(peer)
	if err != nil || p.Status == "revoked" {
		return out, ErrDenied
	}
	if update != nil {
		switch update.Transport {
		case "lan", "tailnet", "wireguard", "relay", "adb", "ssh":
		default:
			if !pluginLink(update.Transport) {
				return out, errors.New("unsupported connection choice")
			}
		}
		prev, err := s.Connection(peer, nil)
		if err != nil {
			return out, err
		}
		kept := maps.Clone(prev.Links)
		if kept == nil {
			kept = map[string]string{}
		}
		maps.Copy(kept, update.Links)
		if pluginLink(update.Transport) {
			if update.Endpoint == "" {
				update.Endpoint = kept[update.Transport]
			}
			kept[update.Transport] = update.Endpoint
		}
		for link, ep := range kept {
			if !pluginLink(link) || !validPluginEndpoint(ep) {
				return out, fmt.Errorf("an address for %s is required", link)
			}
		}
		preferred := update.PreferredTransport
		if preferred == "" {
			preferred = update.Transport
		}
		switch preferred {
		case "auto", "lan", "tailnet", "wireguard", "relay", "adb", "ssh", "hotspot", "wifi_direct":
		default:
			if pluginLink(preferred) {
				break
			}
			return out, errors.New("unsupported preferred connection")
		}
		switch update.PreferredLink {
		case "", "auto", "wifi", "ethernet", "usb_net", "hotspot", "wifi_direct":
		default:
			return out, errors.New("unsupported preferred link")
		}
		if update.ActiveLink != "" &&
			(update.Transport != "lan" || (update.ActiveLink != "hotspot" && update.ActiveLink != "wifi_direct")) {
			return out, errors.New("invalid active direct link")
		}
		if update.Transport == "tailnet" && update.Endpoint == "" && update.TailnetEndpoint != "" {
			update.Endpoint = update.TailnetEndpoint
		}
		if update.Transport == "tailnet" && !validTailnetEndpoint(update.Endpoint) {
			return out, errors.New("valid tailnet endpoint required")
		}
		if update.Transport == "relay" && update.Endpoint != "" && update.Endpoint != RelayRouteEndpoint {
			return out, errors.New("a relay route uses the relay's own endpoint")
		}
		if update.Transport == "wireguard" && !validWireGuardEndpoint(update.Endpoint) {
			return out, errors.New("wireguard requires a private/tunnel endpoint")
		}
		if (update.Transport == "adb" || update.Transport == "ssh") && (update.Endpoint == "" || !validLoopbackEndpoint(update.Endpoint)) {
			return out, errors.New("ADB/SSH tunnel requires an explicit 127.0.0.1:port endpoint")
		}
		if !validLoopbackEndpoint(update.AdbEndpoint) || !validLoopbackEndpoint(update.SshEndpoint) {
			return out, errors.New("fallback ADB/SSH tunnel must use 127.0.0.1:port")
		}
		if !validLanEndpoint(update.LanEndpoint) {
			return out, errors.New("invalid LAN endpoint")
		}
		if update.TailnetEndpoint != "" && !validTailnetEndpoint(update.TailnetEndpoint) {
			return out, errors.New("invalid tailnet endpoint")
		}
		if update.WireGuardEndpoint != "" && !validWireGuardEndpoint(update.WireGuardEndpoint) {
			return out, errors.New("invalid fallback WireGuard endpoint")
		}
		if update.Endpoint != "" && update.Transport == "tailnet" && !validTailnetEndpoint(update.Endpoint) {
			return out, errors.New("invalid tailnet endpoint")
		}
		tailnetEp := update.TailnetEndpoint
		if tailnetEp == "" && update.Transport == "tailnet" {
			tailnetEp = update.Endpoint
		}
		var cleanedFallback []string
		if update.FallbackTransports != nil {
			cleanedFallback = []string{}
		}
		for _, t := range update.FallbackTransports {
			t = strings.TrimSpace(t)
			switch t {
			case "lan":
				cleanedFallback = append(cleanedFallback, t)
			case "adb", "ssh":
				// Older clients stored manual routes in the fallback list.
			case "wireguard":
				if update.WireGuardEndpoint != "" || (update.Transport == "wireguard" && validWireGuardEndpoint(update.Endpoint)) {
					cleanedFallback = append(cleanedFallback, t)
				}
			case "relay":
				cleanedFallback = append(cleanedFallback, t)
			case "tailnet":
				if validTailnetEndpoint(tailnetEp) {
					cleanedFallback = append(cleanedFallback, t)
				}
			default:
				if !pluginLink(t) {
					return out, errors.New("unsupported fallback transport")
				}
				if kept[t] != "" {
					cleanedFallback = append(cleanedFallback, t)
				}
			}
		}
		stored := Connection{
			Transport:          update.Transport,
			PreferredTransport: preferred,
			PreferredLink:      update.PreferredLink,
			ActiveLink:         update.ActiveLink,
			Endpoint:           update.Endpoint,
			FallbackTransports: cleanedFallback,
			LanEndpoint:        update.LanEndpoint,
			TailnetEndpoint:    tailnetEp,
			AdbEndpoint:        update.AdbEndpoint,
			SshEndpoint:        update.SshEndpoint,
			WireGuardEndpoint:  update.WireGuardEndpoint,
			Links:              kept,
		}
		b, e := json.Marshal(stored)
		if e != nil {
			return out, e
		}
		if _, e = s.DB.Exec("INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", "connection."+peer, string(b)); e != nil {
			return out, e
		}
	}
	var raw string
	err = s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", "connection."+peer).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if err == nil {
		out.PreferredTransport = ""
		if e := json.Unmarshal([]byte(raw), &out); e != nil {
			return out, e
		}
		if out.PreferredTransport == "" {
			out.PreferredTransport = out.Transport
		}
		out.FallbackTransports = slices.DeleteFunc(out.FallbackTransports, func(t string) bool {
			return t == "adb" || t == "ssh"
		})
	}
	var rateRaw string
	if e := s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", "rate."+peer).Scan(&rateRaw); e == nil {
		var r rateRecord
		if json.Unmarshal([]byte(rateRaw), &r) == nil {
			out.LastMiBPerSecond = r.MiBPerSecond
			out.LastRateTransport = r.Transport
			out.LastRateObservedAt = r.ObservedAt
		}
	}
	_ = s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", "handshake."+peer).Scan(&out.LastHandshakeAt)
	if last := s.LastPeerContact(peer); last.At > 0 && last.At/1000 >= out.LastHandshakeAt {
		out.LastHandshakeAt = last.At / 1000
		out.LastHandshakeTransport = last.Transport
	}
	return out, nil
}

type PeerAction struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Kind       string `json:"kind"` // "command" | "toggle"
	Command    string `json:"command"`
	OffCommand string `json:"off_command,omitempty"`
	Active     bool   `json:"active,omitempty"`
	AsRoot     bool   `json:"as_root,omitempty"`
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	User       string `json:"user,omitempty"`
}

// PeerSSHProfile persists user-supplied non-secret SSH metadata per machine.
// Passwords/passphrases are never persisted; Tailscale SSH stores username/host only (no private key).
type PeerSSHProfile struct {
	Host            string `json:"host,omitempty"`
	Port            int    `json:"port,omitempty"`
	User            string `json:"user,omitempty"`
	ExpectedHostKey string `json:"expected_host_key,omitempty"`
	ViaTailnet      bool   `json:"via_tailnet,omitempty"`
	PrivateKeyPEM   string `json:"private_key_pem,omitempty"`
}

func (s *Store) PeerActions(peer string, update []PeerAction, save bool) ([]PeerAction, error) {
	if _, err := s.Peer(peer); err != nil {
		return nil, ErrDenied
	}
	if save {
		cleaned := make([]PeerAction, 0, len(update))
		for _, a := range update {
			label := strings.TrimSpace(a.Label)
			cmd := strings.TrimSpace(a.Command)
			if a.ID == "" || label == "" || cmd == "" {
				return nil, errors.New("action id, label, and command required")
			}
			if a.Kind != "command" && a.Kind != "toggle" {
				return nil, errors.New("unsupported action kind")
			}
			if a.Kind == "toggle" && strings.TrimSpace(a.OffCommand) == "" {
				return nil, errors.New("toggle requires off_command")
			}
			cleaned = append(cleaned, PeerAction{
				ID:         a.ID,
				Label:      label,
				Kind:       a.Kind,
				Command:    cmd,
				OffCommand: strings.TrimSpace(a.OffCommand),
				Active:     a.Active,
				AsRoot:     a.AsRoot,
				Host:       strings.TrimSpace(a.Host),
				Port:       a.Port,
				User:       strings.TrimSpace(a.User),
			})
		}
		b, err := json.Marshal(cleaned)
		if err != nil {
			return nil, err
		}
		if _, err = s.DB.Exec("INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", "actions."+peer, string(b)); err != nil {
			return nil, err
		}
		return cleaned, nil
	}
	var raw string
	err := s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", "actions."+peer).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []PeerAction{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []PeerAction
	if err = json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []PeerAction{}
	}
	return out, nil
}

func (s *Store) sshProfileByPrefKey(prefKey string, update *PeerSSHProfile) (PeerSSHProfile, error) {
	if update != nil {
		cleanHost := strings.TrimSpace(update.Host)
		port := update.Port
		if port <= 0 {
			port = 22
		}
		isTailnet := update.ViaTailnet || strings.HasPrefix(cleanHost, "100.") || strings.HasSuffix(cleanHost, ".ts.net")
		stored := PeerSSHProfile{
			Host:            cleanHost,
			Port:            port,
			User:            strings.TrimSpace(update.User),
			ExpectedHostKey: strings.TrimSpace(update.ExpectedHostKey),
			ViaTailnet:      isTailnet,
		}
		b, err := json.Marshal(stored)
		if err != nil {
			return PeerSSHProfile{}, err
		}
		if _, err = s.DB.Exec("INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", prefKey, string(b)); err != nil {
			return PeerSSHProfile{}, err
		}
		return stored, nil
	}
	var raw string
	err := s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", prefKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return PeerSSHProfile{}, nil
	}
	if err != nil {
		return PeerSSHProfile{}, err
	}
	var out PeerSSHProfile
	if err = json.Unmarshal([]byte(raw), &out); err != nil {
		return PeerSSHProfile{}, err
	}
	out.PrivateKeyPEM = ""
	return out, nil
}

// PeerSSH reads or saves per-peer SSH connection metadata (username & optional non-Tailscale key).
func (s *Store) PeerSSH(peer string, update *PeerSSHProfile) (PeerSSHProfile, error) {
	if _, err := s.Peer(peer); err != nil {
		return PeerSSHProfile{}, ErrDenied
	}
	return s.sshProfileByPrefKey("ssh."+peer, update)
}

// HostSSH reads or saves per-host SSH connection metadata (for setup/bootstrap reuse before pairing).
func (s *Store) HostSSH(host string, update *PeerSSHProfile) (PeerSSHProfile, error) {
	clean := strings.ToLower(strings.TrimSpace(host))
	if clean == "" {
		return PeerSSHProfile{}, nil
	}
	return s.sshProfileByPrefKey("ssh.host."+clean, update)
}
