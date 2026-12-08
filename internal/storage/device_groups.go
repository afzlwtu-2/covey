package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// Device groups answer "what kind of device is this?" when it is added: a Normal device (an
// owner's own), a Support device, a Hidden one, or a group the user made. A group is a
// template: the access its members get on this device and whether they are kept out of the
// main device list. Each device (a paired peer or a saved SSH-only host) is in at most one group.

const (
	deviceGroupsKey   = "device-groups-v1"
	peerGroupPrefix   = "peer-group-v1:"
	maxDeviceGroups   = 32
	maxGroupNameBytes = 48
	// GroupOwner, GroupSupport and GroupHidden are the groups every device has; their access and
	// names can be edited but they cannot be removed.
	GroupOwner   = "owner"
	GroupSupport = "support"
	GroupHidden  = "hidden"
)

// DeviceGroup is one group.
type DeviceGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Access  []string `json:"access"`
	Hidden  bool     `json:"hidden"`
	Builtin bool     `json:"builtin,omitempty"`
}

func defaultDeviceGroups() []DeviceGroup {
	return []DeviceGroup{
		{ID: GroupOwner, Name: "Normal devices (Owner)", Builtin: true, Access: slices.Clone(AccessResources)},
		{ID: GroupSupport, Name: "Support", Builtin: true, Access: []string{"files:browse", "desktop:view", "share:text"}},
		{ID: GroupHidden, Name: "Hidden devices", Builtin: true, Hidden: true, Access: []string{}},
	}
}

var groupIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func cleanGroup(g DeviceGroup) (DeviceGroup, error) {
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" || len(g.Name) > maxGroupNameBytes {
		return g, errors.New("a group needs a name of up to 48 characters")
	}
	if !groupIDPattern.MatchString(g.ID) {
		return g, errors.New("invalid group id")
	}
	access, err := normalizeAccess(g.Access)
	if err != nil {
		return g, err
	}
	g.Access = access
	return g, nil
}

// DeviceGroups returns the built-in groups (with any edits) followed by the user's own.
func (s *Store) DeviceGroups(ctx context.Context) ([]DeviceGroup, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", deviceGroupsKey).Scan(&raw)
	saved := []DeviceGroup{}
	if err == nil {
		if err = json.Unmarshal([]byte(raw), &saved); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out := defaultDeviceGroups()
	for _, g := range saved {
		g.Access = slices.DeleteFunc(g.Access, func(r string) bool { return slices.Contains(retiredScopes, r) })
		if i := slices.IndexFunc(out, func(d DeviceGroup) bool { return d.ID == g.ID }); i >= 0 {
			g.Builtin = true
			if g.Access == nil {
				g.Access = []string{}
			}
			out[i] = g
		} else {
			g.Builtin = false
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *Store) saveDeviceGroups(ctx context.Context, groups []DeviceGroup) error {
	b, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", deviceGroupsKey, string(b))
	return err
}

// SaveDeviceGroup creates a group or edits one (built-in ones keep their id and cannot lose
// "hidden" being their point, but may be renamed or given other access). Members of an edited
// group get its new access.
func (s *Store) SaveDeviceGroup(ctx context.Context, g DeviceGroup) (DeviceGroup, error) {
	g, err := cleanGroup(g)
	if err != nil {
		return g, err
	}
	groups, err := s.DeviceGroups(ctx)
	if err != nil {
		return g, err
	}
	i := slices.IndexFunc(groups, func(d DeviceGroup) bool { return d.ID == g.ID })
	switch {
	case i >= 0 && groups[i].Builtin:
		g.Builtin = true
		g.Hidden = groups[i].Hidden // Hidden stays hidden; the others stay in the list
		groups[i] = g
	case i >= 0:
		groups[i] = g
	default:
		if len(groups) >= maxDeviceGroups {
			return g, errors.New("too many groups")
		}
		if slices.ContainsFunc(groups, func(d DeviceGroup) bool { return strings.EqualFold(d.Name, g.Name) }) {
			return g, errors.New("a group with this name already exists")
		}
		groups = append(groups, g)
	}
	if err = s.saveDeviceGroups(ctx, groups); err != nil {
		return g, err
	}
	members, err := s.GroupMembers(ctx, g.ID)
	if err != nil {
		return g, err
	}
	for _, m := range members {
		if _, e := s.SetPeerAccess(ctx, m, g.Access); e != nil && !errors.Is(e, ErrDenied) {
			return g, e
		}
	}
	return g, nil
}

// DeleteDeviceGroup removes a custom group; its members are ungrouped and keep their access.
func (s *Store) DeleteDeviceGroup(ctx context.Context, id string) error {
	groups, err := s.DeviceGroups(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(groups, func(d DeviceGroup) bool { return d.ID == id })
	if i < 0 {
		return errors.New("no such group")
	}
	if groups[i].Builtin {
		return errors.New("built-in groups cannot be removed")
	}
	members, err := s.GroupMembers(ctx, id)
	if err != nil {
		return err
	}
	for _, m := range members {
		if _, err = s.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", peerGroupPrefix+m); err != nil {
			return err
		}
	}
	custom := []DeviceGroup{}
	for _, g := range slices.Delete(groups, i, i+1) {
		if !g.Builtin {
			custom = append(custom, g)
		}
	}
	// Keep edits to the built-ins too.
	saved := []DeviceGroup{}
	for _, g := range groups {
		if g.Builtin {
			saved = append(saved, g)
		}
	}
	return s.saveDeviceGroups(ctx, append(saved, custom...))
}

// knownDevice reports whether id is a peer or a saved SSH-only host.
func (s *Store) knownDevice(ctx context.Context, id string) bool {
	if p, err := s.Peer(id); err == nil && p.ID != "" {
		return true
	}
	_, err := s.SSHHost(ctx, id)
	return err == nil
}

// PeerGroup returns the group a device is in ("" for none).
func (s *Store) PeerGroup(ctx context.Context, id string) (string, error) {
	var g string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", peerGroupPrefix+id).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return g, err
}

// SetPeerGroup puts a device (paired peer or SSH-only host) into a group; "" removes it from
// any group. A paired peer gets the group's access; an SSH-only host has none to set.
func (s *Store) SetPeerGroup(ctx context.Context, id, group string) error {
	if !s.knownDevice(ctx, id) {
		return ErrDenied
	}
	if group == "" {
		_, err := s.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", peerGroupPrefix+id)
		return err
	}
	groups, err := s.DeviceGroups(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(groups, func(d DeviceGroup) bool { return d.ID == group })
	if i < 0 {
		return errors.New("no such group")
	}
	if p, perr := s.Peer(id); perr == nil && p.Status == "paired" {
		if _, err = s.SetPeerAccess(ctx, id, groups[i].Access); err != nil {
			return err
		}
	}
	_, err = s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", peerGroupPrefix+id, group)
	return err
}

// GroupMembers lists the device ids in a group.
func (s *Store) GroupMembers(ctx context.Context, group string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT key FROM preferences WHERE key GLOB ? AND value=?", peerGroupPrefix+"*", group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, strings.TrimPrefix(k, peerGroupPrefix))
	}
	return out, rows.Err()
}
