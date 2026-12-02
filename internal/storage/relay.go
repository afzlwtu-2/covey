package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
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
	// InviteClass (owner) is the relay class given to devices that pair with an invitation
	// created while relays are set up: "limited" (default), "trusted" or "off".
	InviteClass string `json:"invite_class,omitempty"`
	// Invites (owner) maps an invitation token hash to the class its device receives once
	// it pairs; entries expire with the invitation.
	Invites map[string]RelayInvite `json:"invites,omitempty"`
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

func (s *Store) SaveRelaySettings(ctx context.Context, in RelaySettings) (RelaySettings, error) {
	out, err := validateRelaySettings(in)
	if err != nil {
		return RelaySettings{}, err
	}
	b, _ := json.Marshal(out)
	_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", relayPreference, string(b))
	return out, err
}
