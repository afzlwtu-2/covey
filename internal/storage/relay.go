package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const relayPreference = "relay-v1"

// RelayEndpoint is one covey-relay server (docs/RELAY.md).
// URL is normally plain ws:// (Covey's end-to-end mTLS is the only encryption);
// Fallback is wss:// for networks that break plain WebSocket.
type RelayEndpoint struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Fallback string `json:"fallback,omitempty"`
}

func relayURL(raw string, tlsOnly bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid relay URL")
	}
	if u.Scheme != "wss" && (tlsOnly || u.Scheme != "ws") {
		return "", errors.New("relay URL must be ws:// or wss:// (fallback: wss://)")
	}
	return u.String(), nil
}

// RelaySettings is this device's relay configuration. Fleet is the owner device's ID;
// on the owner it is this device's own ID and Peers holds the per-device approvals
// ("trusted" or "limited") that the owner signs into the relay policy.
type RelaySettings struct {
	Enabled bool              `json:"enabled"`
	Fleet   string            `json:"fleet"`
	Relays  []RelayEndpoint   `json:"relays"`
	Peers   map[string]string `json:"peers,omitempty"`
	Epoch   int64             `json:"epoch,omitempty"`
	// Owners are the devices that may sign the relay policy, as the relay last reported
	// them. Empty means only Fleet, the first owner. An owner can make another device an
	// owner and remove owners; owners never pair with each other.
	Owners []string `json:"owners,omitempty"`
	// Dirty holds approvals this owner changed that the relay may not have yet ("off"
	// removes), so a policy push applies them on top of the policy the relay holds.
	Dirty map[string]string `json:"dirty,omitempty"`
	// InviteClass (owner) is the relay class given to devices that pair with an invitation
	// created while relays are set up: "limited" (default), "trusted" or "off".
	InviteClass string `json:"invite_class,omitempty"`
	// Invites (owner) maps an invitation token hash to the class its device receives once
	// it pairs; entries expire with the invitation.
	Invites map[string]RelayInvite `json:"invites,omitempty"`
	// Doze (wake on demand) drops this device's relay connections after DozeIdle seconds
	// without use (default 120). A relay with a push gateway wakes it when a paired device
	// dials; it only takes effect once this device has a push token and a relay that can
	// send pushes.
	Doze     bool `json:"doze,omitempty"`
	DozeIdle int  `json:"doze_idle,omitempty"`
}

type RelayInvite struct {
	Class   string `json:"class"`
	Expires int64  `json:"expires"`
}

var relayName = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func validateRelaySettings(in RelaySettings) (RelaySettings, error) {
	in.Fleet = strings.ToLower(strings.TrimSpace(in.Fleet))
	if in.Fleet != "" {
		if id, ok := normalizePeerID(in.Fleet); !ok {
			return in, errors.New("relay fleet must be a device ID")
		} else {
			in.Fleet = id
		}
	}
	if in.DozeIdle != 0 && (in.DozeIdle < 30 || in.DozeIdle > 24*3600) {
		return in, errors.New("doze idle time must be 30 s to 24 h")
	}
	if in.Enabled && (in.Fleet == "" || len(in.Relays) == 0) {
		return in, errors.New("relay needs a fleet and at least one relay")
	}
	seen := map[string]bool{}
	for i, r := range in.Relays {
		r.Name = strings.ToLower(strings.TrimSpace(r.Name))
		if !relayName.MatchString(r.Name) || seen[r.Name] {
			return in, fmt.Errorf("invalid or duplicate relay name %q", r.Name)
		}
		seen[r.Name] = true
		u, err := relayURL(r.URL, false)
		if err != nil {
			return in, fmt.Errorf("relay %s: %w", r.Name, err)
		}
		r.URL = u
		if r.Fallback != "" {
			if r.Fallback, err = relayURL(r.Fallback, true); err != nil {
				return in, fmt.Errorf("relay %s fallback: %w", r.Name, err)
			}
		}
		in.Relays[i] = r
	}
	peers := map[string]string{}
	for id, class := range in.Peers {
		pid, ok := normalizePeerID(id)
		if !ok || pid == in.Fleet {
			return in, fmt.Errorf("invalid relay peer %q", id)
		}
		switch class {
		case "trusted", "limited":
			peers[pid] = class
		case "", "off":
		default:
			return in, fmt.Errorf("invalid relay class %q", class)
		}
	}
	in.Peers = peers
	var owners []string
	for _, o := range in.Owners {
		oid, ok := normalizePeerID(o)
		if !ok {
			return in, fmt.Errorf("invalid relay owner %q", o)
		}
		if !slices.Contains(owners, oid) {
			owners = append(owners, oid)
		}
	}
	if len(owners) > MaxRelayOwners {
		return in, errors.New("too many relay owners")
	}
	slices.Sort(owners)
	in.Owners = owners
	dirty := map[string]string{}
	for id, class := range in.Dirty {
		pid, ok := normalizePeerID(id)
		if !ok {
			return in, fmt.Errorf("invalid relay peer %q", id)
		}
		switch class {
		case "trusted", "limited", "off":
			dirty[pid] = class
		default:
			return in, fmt.Errorf("invalid relay class %q", class)
		}
	}
	in.Dirty = dirty
	switch in.InviteClass {
	case "", "limited", "trusted", "off":
	default:
		return in, fmt.Errorf("invalid invite class %q", in.InviteClass)
	}
	invites := map[string]RelayInvite{}
	now := time.Now().Unix()
	for h, inv := range in.Invites {
		if inv.Expires > now && (inv.Class == "limited" || inv.Class == "trusted") && len(h) == 64 {
			invites[h] = inv
		}
	}
	in.Invites = invites
	return in, nil
}

// MaxRelayOwners bounds the owner list (the relay enforces the same limit).
const MaxRelayOwners = 16

// IsOwner reports whether id may sign the relay policy: any listed owner, or the first
// owner (Fleet) while no list is known.
func (r RelaySettings) IsOwner(id string) bool {
	if id == "" {
		return false
	}
	if len(r.Owners) == 0 {
		return r.Fleet == id
	}
	return slices.Contains(r.Owners, id)
}

// OwnerList is every owner ID, never empty once a fleet is set.
func (r RelaySettings) OwnerList() []string {
	if len(r.Owners) > 0 {
		return append([]string(nil), r.Owners...)
	}
	if r.Fleet != "" {
		return []string{r.Fleet}
	}
	return nil
}

// ErrOwnersDoNotPair is returned when two relay owners would pair with each other.
var ErrOwnersDoNotPair = errors.New("two relay owner devices cannot pair with each other")

// CheckOwnerPair refuses a pairing between two owners. self is this device's ID.
func (s *Store) CheckOwnerPair(ctx context.Context, self, other string) error {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return err
	}
	if cfg.IsOwner(self) && cfg.IsOwner(other) {
		return ErrOwnersDoNotPair
	}
	return nil
}

// EffectiveInviteClass is the class new invitations grant ("limited" unless changed).
func (r RelaySettings) EffectiveInviteClass() string {
	if r.InviteClass == "" {
		return "limited"
	}
	return r.InviteClass
}

// ClaimRelayInvite records the relay class for a device that just requested pairing with
// a relay-enabled invitation. The class applies only once the owner approves the pairing.
func (s *Store) ClaimRelayInvite(ctx context.Context, token, peer string) error {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return err
	}
	inv, ok := cfg.Invites[Hash(token)]
	if !ok || inv.Expires <= time.Now().Unix() {
		return nil
	}
	delete(cfg.Invites, Hash(token))
	if _, exists := cfg.Peers[peer]; !exists {
		cfg.Peers[peer] = inv.Class
		if cfg.Dirty == nil {
			cfg.Dirty = map[string]string{}
		}
		cfg.Dirty[peer] = inv.Class
	}
	_, err = s.SaveRelaySettings(ctx, cfg)
	return err
}

func (s *Store) RelaySettings(ctx context.Context) (RelaySettings, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", relayPreference).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return RelaySettings{Peers: map[string]string{}}, nil
	}
	if err != nil {
		return RelaySettings{}, err
	}
	var out RelaySettings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return RelaySettings{}, err
	}
	if out.Peers == nil {
		out.Peers = map[string]string{}
	}
	return out, nil
}

// withdrawRelayPeerTx takes a removed device's relay access away. Once the device is gone
// the next policy push can no longer tell that it is unpaired, so the approval is marked
// "off" for that push instead of lingering on the relays.
func withdrawRelayPeerTx(tx *sql.Tx, id string) error {
	var raw string
	err := tx.QueryRow("SELECT value FROM preferences WHERE key=?", relayPreference).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg RelaySettings
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return err
	}
	_, approved := cfg.Peers[id]
	_, pending := cfg.Dirty[id]
	if !approved && !pending {
		return nil
	}
	delete(cfg.Peers, id)
	if cfg.Dirty == nil {
		cfg.Dirty = map[string]string{}
	}
	cfg.Dirty[id] = "off"
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE preferences SET value=? WHERE key=?", string(b), relayPreference)
	return err
}

// ErrOtherRelayFleet means this device already uses another owner's relays.
var ErrOtherRelayFleet = errors.New("this device already uses another owner's relays")

// JoinRelayFleet saves an owner's relays. A device without relays joins and turns them
// on; a device of the same owner gains any relays it lacks and keeps its on/off choice
// unless enable is set (a new invitation from that owner). It returns "joined",
// "updated" or "already".
func (s *Store) JoinRelayFleet(ctx context.Context, fleet string, relays []RelayEndpoint, enable bool) (string, error) {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return "", err
	}
	fleet = strings.ToLower(strings.TrimSpace(fleet))
	if cfg.Fleet != "" && cfg.Fleet != fleet {
		return "", ErrOtherRelayFleet
	}
	status := "already"
	if cfg.Fleet == "" {
		cfg.Fleet, cfg.Enabled, status = fleet, true, "joined"
	} else if enable && !cfg.Enabled {
		cfg.Enabled, status = true, "updated"
	}
	known := map[string]bool{}
	for _, r := range cfg.Relays {
		known[strings.ToLower(strings.TrimSpace(r.Name))] = true
	}
	for _, r := range relays {
		if name := strings.ToLower(strings.TrimSpace(r.Name)); !known[name] {
			known[name] = true
			cfg.Relays = append(cfg.Relays, r)
			if status == "already" {
				status = "updated"
			}
		}
	}
	if status == "already" {
		return status, nil
	}
	_, err = s.SaveRelaySettings(ctx, cfg)
	return status, err
}

func (s *Store) SaveRelaySettings(ctx context.Context, in RelaySettings) (RelaySettings, error) {
	out, err := validateRelaySettings(in)
	if err != nil {
		return RelaySettings{}, err
	}
	b, _ := json.Marshal(out)
	_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", relayPreference, string(b))
	return out, err
}
