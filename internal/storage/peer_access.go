package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
)

// Per-device access is the plain answer to "what may this paired device do on this device?":
// a list of services the owner ticked on that device's page. Once a device has one, it decides
// for that device alone. Devices without one fall back to ACL rules and tags (docs/ACL.md),
// which stay for setting many devices at once.

const peerAccessPrefix = "peer-access-v1:"

// AccessResources are the services a device grant can hold, in the order the app lists them.
// "ssh" is the terminal: allowing it allows running commands too.
var AccessResources = []string{
	"files:browse", "files:read", "ssh", "desktop:view", "desktop:control",
	"share:text", "share:file", "sync", "termux", "actions", "link",
	// "introduce" lets the device pair other devices it is paired with to this one. It is only
	// ever honoured when granted explicitly (MayIntroduce) and is never handed on.
	"introduce",
	// The Agent Hub (rules, memories, guides, sessions, MCP servers, credentials): names only,
	// read (Markdown and credential values after unlock), or manage (add, edit, delete). Like
	// "introduce", only an explicit grant gives it.
	"hub:names", "hub:read", "hub:manage",
}

// PeerAccess is one device's explicit grant.
type PeerAccess struct {
	Explicit  bool     `json:"explicit"`
	Resources []string `json:"resources"`
}

func normalizeAccess(in []string) ([]string, error) {
	set := map[string]bool{}
	for _, r := range in {
		if slices.Contains(retiredScopes, r) {
			continue
		}
		if !slices.Contains(AccessResources, r) {
			return nil, errors.New("unknown access scope: " + r)
		}
		set[r] = true
	}
	// Reading a file means being able to see it; controlling a screen includes viewing it.
	if set["files:read"] {
		set["files:browse"] = true
	}
	if set["desktop:control"] {
		set["desktop:view"] = true
	}
	// Managing the hub includes reading it, and reading includes the names.
	if set["hub:manage"] {
		set["hub:read"] = true
	}
	if set["hub:read"] {
		set["hub:names"] = true
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return slices.Index(AccessResources, out[i]) < slices.Index(AccessResources, out[j])
	})
	return out, nil
}

func (a PeerAccess) allows(resource string) bool {
	return slices.Contains(a.Resources, resource)
}

func (s *Store) explicitAccess(ctx context.Context, peer string) (PeerAccess, bool, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", peerAccessPrefix+peer).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return PeerAccess{Resources: []string{}}, false, nil
	}
	if err != nil {
		return PeerAccess{}, false, err
	}
	var res []string
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return PeerAccess{}, false, err
	}
	res = slices.DeleteFunc(res, func(r string) bool { return slices.Contains(retiredScopes, r) })
	if res == nil {
		res = []string{}
	}
	return PeerAccess{Explicit: true, Resources: res}, true, nil
}

// PeerAccess returns the device's explicit grant, if the owner set one.
func (s *Store) PeerAccess(ctx context.Context, peer string) (PeerAccess, error) {
	id, ok := normalizePeerID(peer)
	if !ok {
		return PeerAccess{}, ErrDenied
	}
	a, _, err := s.explicitAccess(ctx, id)
	return a, err
}

// SetPeerAccess replaces what a paired device may use. An empty list is an explicit "nothing".
func (s *Store) SetPeerAccess(ctx context.Context, peer string, resources []string) (PeerAccess, error) {
	p, err := s.Peer(peer)
	if err != nil || p.Status != "paired" {
		return PeerAccess{}, ErrDenied
	}
	clean, err := normalizeAccess(resources)
	if err != nil {
		return PeerAccess{}, err
	}
	b, _ := json.Marshal(clean)
	if _, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", peerAccessPrefix+p.ID, string(b)); err != nil {
		return PeerAccess{}, err
	}
	return PeerAccess{Explicit: true, Resources: clean}, nil
}

// ResetPeerAccess drops the explicit grant: the device follows ACL rules and tags again.
func (s *Store) ResetPeerAccess(ctx context.Context, peer string) error {
	id, ok := normalizePeerID(peer)
	if !ok {
		return ErrDenied
	}
	_, err := s.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", peerAccessPrefix+id)
	return err
}

// effectiveResources lists what the device may use now, whichever layer decides.
func (s *Store) effectiveResources(ctx context.Context, peer string) ([]string, error) {
	ev, err := s.EvaluatePeerACL(ctx, peer)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ev.Decisions {
		if d.Allowed && slices.Contains(AccessResources, d.Resource) {
			out = append(out, d.Resource)
		}
	}
	return out, nil
}

// StartPeerAccess turns what a device may do today into an explicit grant, so that changing one
// service leaves the others as they were.
func (s *Store) StartPeerAccess(ctx context.Context, peer string) (PeerAccess, error) {
	a, err := s.PeerAccess(ctx, peer)
	if err != nil || a.Explicit {
		return a, err
	}
	now, err := s.effectiveResources(ctx, peer)
	if err != nil {
		return a, err
	}
	// Remote desktop never follows from rules being off; only the owner's own level counts.
	now = slices.DeleteFunc(now, func(r string) bool { return r == "desktop:view" || r == "desktop:control" })
	level, err := s.DesktopAccess(ctx, peer)
	if err == nil {
		switch level {
		case DesktopControl:
			now = append(now, "desktop:view", "desktop:control")
		case DesktopView:
			now = append(now, "desktop:view")
		}
	}
	return s.SetPeerAccess(ctx, peer, now)
}

// Agent Hub access levels, from least to most.
const (
	HubNone   = "none"
	HubNames  = "names"
	HubRead   = "read"
	HubManage = "manage"
)

// HubAccess is how much of this device's Agent Hub a paired device may use. Only the
// owner's explicit grant on that device's page counts; rules and tags never open it.
func (s *Store) HubAccess(ctx context.Context, peer string) (string, error) {
	p, err := s.Peer(peer)
	if err != nil || p.Status != "paired" {
		return HubNone, ErrDenied
	}
	acc, ok, err := s.explicitAccess(ctx, p.ID)
	if err != nil || !ok {
		return HubNone, err
	}
	switch {
	case acc.allows("hub:manage"):
		return HubManage, nil
	case acc.allows("hub:read"):
		return HubRead, nil
	case acc.allows("hub:names"):
		return HubNames, nil
	}
	return HubNone, nil
}

// HubAllows says whether level covers need (names < read < manage).
func HubAllows(level, need string) bool {
	rank := map[string]int{HubNone: 0, HubNames: 1, HubRead: 2, HubManage: 3}
	return rank[level] >= rank[need] && rank[need] > 0
}
