// What a Server Agent's paired devices need from it: each device's list, the parts added for them, and removing a part once no paired device needs it.
package storage

import (
	"covey/internal/features"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

const (
	serverNeedsKey = "server-addons.v1"
	// serverSentPrefix + peer is what this device last told that server.
	serverSentPrefix = "server-addons.sent.v1."
)

// ServerNeeds is a server's record of its devices' add-ons.
type ServerNeeds struct {
	// Devices maps a paired device to its add-ons that have a server part.
	Devices map[string][]string `json:"devices"`
	// Added lists parts that came with a device's add-on. Only these leave by themselves.
	Added []string `json:"added"`
	// Readings lists devices whose Monitoring add-on allowed them this server's readings.
	Readings []string `json:"readings,omitempty"`
}

// ServerNeedsUpdate is one change. Device and Wants replace that device's list; On and Off are
// the owner's own choices, which no device's add-on changes later.
type ServerNeedsUpdate struct {
	Device  string
	Wants   []string
	On, Off []string
}

func without(list []string, id string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(v string) bool { return v == id })
}

func readServerNeeds(tx *sql.Tx) (ServerNeeds, error) {
	n := ServerNeeds{Devices: map[string][]string{}}
	var raw string
	err := tx.QueryRow("SELECT value FROM preferences WHERE key=?", serverNeedsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return n, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &n)
	}
	if n.Devices == nil {
		n.Devices = map[string][]string{}
	}
	return n, err
}

func putPreference(tx *sql.Tx, key string, v any) error {
	b, err := json.Marshal(v)
	if err == nil {
		_, err = tx.Exec("INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, string(b))
	}
	return err
}

// UpdateServerNeeds applies one change and the services that follow from it together. Without a
// change it only forgets devices that are no longer paired.
func (s *Store) UpdateServerNeeds(u ServerNeedsUpdate) (features.Inventory, ServerNeeds, error) {
	var inv features.Inventory
	tx, err := s.DB.Begin()
	if err != nil {
		return inv, ServerNeeds{}, err
	}
	defer tx.Rollback()
	// Take the write lock before reading: two devices may report at the same moment.
	if _, err = tx.Exec("UPDATE preferences SET value=value WHERE key=?", serverNeedsKey); err != nil {
		return inv, ServerNeeds{}, err
	}
	needs, err := readServerNeeds(tx)
	if err != nil {
		return inv, needs, err
	}
	before, _ := json.Marshal(needs)
	inv = features.Default(true)
	var raw string
	switch err = tx.QueryRow("SELECT value FROM preferences WHERE key=?", inventoryKey).Scan(&raw); {
	case err == nil:
		if inv, err = decodeInventory(raw); err != nil {
			return inv, needs, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return inv, needs, err
	}
	old := inv

	paired := func(id string) (bool, error) {
		var n int
		err := tx.QueryRow("SELECT count(*) FROM peers WHERE id=? AND status='paired'", id).Scan(&n)
		return n == 1, err
	}
	for id := range needs.Devices {
		ok, err := paired(id)
		if err != nil {
			return inv, needs, err
		}
		if !ok {
			delete(needs.Devices, id)
			needs.Readings = without(needs.Readings, id)
		}
	}
	on, off := slices.Clone(u.On), slices.Clone(u.Off)
	for _, id := range append(slices.Clone(on), off...) {
		needs.Added = without(needs.Added, id)
	}
	if u.Device != "" {
		if ok, err := paired(u.Device); err != nil || !ok {
			return inv, needs, errors.Join(err, ErrDenied)
		}
		had, wants := needs.Devices[u.Device], features.NeedServer(u.Wants)
		if len(wants) == 0 {
			delete(needs.Devices, u.Device)
		} else {
			needs.Devices[u.Device] = wants
		}
		// Only an add-on that is new on the device adds its parts, so a part the owner turned
		// off here stays off.
		fresh := slices.DeleteFunc(slices.Clone(wants), func(id string) bool { return slices.Contains(had, id) })
		for _, id := range features.PartsFor(fresh) {
			on = append(on, id)
			if !inv.Has(id) && !slices.Contains(needs.Added, id) {
				needs.Added = append(needs.Added, id)
			}
		}
		key := monitorPermissionPrefix + u.Device
		if slices.Contains(fresh, "monitor") {
			var has int
			if err = tx.QueryRow("SELECT count(*) FROM preferences WHERE key=?", key).Scan(&has); err != nil {
				return inv, needs, err
			}
			if has == 0 {
				if _, err = tx.Exec("INSERT INTO preferences(key,value) VALUES(?,'1')", key); err != nil {
					return inv, needs, err
				}
				needs.Readings = append(needs.Readings, u.Device)
			}
		} else if !slices.Contains(wants, "monitor") && slices.Contains(needs.Readings, u.Device) {
			if _, err = tx.Exec("DELETE FROM preferences WHERE key=?", key); err != nil {
				return inv, needs, err
			}
			needs.Readings = without(needs.Readings, u.Device)
		}
	}
	var wanted []string
	for _, list := range needs.Devices {
		wanted = append(wanted, features.PartsFor(list)...)
	}
	for _, id := range slices.Clone(needs.Added) {
		if !slices.Contains(wanted, id) {
			off = append(off, id)
			needs.Added = without(needs.Added, id)
		}
	}
	if inv, err = inv.ChangeServerParts(on, off); err != nil {
		return old, needs, err
	}
	changed := inv.Revision != old.Revision
	if changed {
		if err = putPreference(tx, inventoryKey+".backup", old); err == nil {
			err = putPreference(tx, inventoryKey, inv)
		}
		if err != nil {
			return old, needs, err
		}
	}
	if after, _ := json.Marshal(needs); string(after) != string(before) {
		if err = putPreference(tx, serverNeedsKey, needs); err != nil {
			return old, needs, err
		}
	} else if !changed {
		return inv, needs, nil
	}
	if err = tx.Commit(); err != nil {
		return old, needs, err
	}
	if changed {
		s.NotifyModules()
	}
	return inv, needs, nil
}

// StartBareServer gives a server that has never been paired or configured an empty list of
// services. Any other installation keeps what it has.
func (s *Store) StartBareServer() (bool, error) {
	b, _ := json.Marshal(features.Default(false))
	res, err := s.DB.Exec("INSERT OR IGNORE INTO preferences(key,value) SELECT ?,? WHERE NOT EXISTS(SELECT 1 FROM peers)", inventoryKey, string(b))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		s.NotifyModules()
	}
	return n > 0, err
}

// ServerSent is what this device last told a server, and why the newest list has not arrived:
// "" (it has), "offline" or "denied".
type ServerSent struct {
	Addons  []string `json:"addons"`
	Problem string   `json:"problem,omitempty"`
}

func (s *Store) ServerSent(peer string) (ServerSent, bool) {
	var v ServerSent
	raw, ok, err := s.Preference(serverSentPrefix + peer)
	return v, err == nil && ok && json.Unmarshal([]byte(raw), &v) == nil
}

// SetServerSent saves it for a paired device; nil forgets it.
func (s *Store) SetServerSent(peer string, v *ServerSent) error {
	if v == nil {
		_, err := s.DB.Exec("DELETE FROM preferences WHERE key=?", serverSentPrefix+peer)
		return err
	}
	b, err := json.Marshal(v)
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO preferences(key,value) SELECT ?,? WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status='paired')
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, serverSentPrefix+peer, string(b), peer)
	}
	return err
}

// ModulesChosen reports whether this device has its own list of services. A command-line
// installation from before add-ons has none.
func (s *Store) ModulesChosen() bool {
	_, ok, err := s.Preference(inventoryKey)
	return err == nil && ok
}
