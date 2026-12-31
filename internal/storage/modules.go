// Persist module choices and one recovery snapshot atomically without changing peer grants.
package storage

import (
	"covey/internal/features"
	"encoding/json"
	"errors"
	"sync"
)

// moduleSignal wakes everything in this process that follows the service choices.
type moduleSignal struct {
	mu      sync.Mutex
	changed chan struct{}
}

// ModulesChanged is closed at the next possible change. Read the choices after taking it.
func (s *Store) ModulesChanged() <-chan struct{} {
	s.modules.mu.Lock()
	defer s.modules.mu.Unlock()
	if s.modules.changed == nil {
		s.modules.changed = make(chan struct{})
	}
	return s.modules.changed
}

// NotifyModules reports a change, also one another process made.
func (s *Store) NotifyModules() {
	s.modules.mu.Lock()
	defer s.modules.mu.Unlock()
	if s.modules.changed != nil {
		close(s.modules.changed)
		s.modules.changed = nil
	}
}

const inventoryKey = "modules.v1"

func decodeInventory(raw string) (features.Inventory, error) {
	var v features.Inventory
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return v, errors.New("unreadable service inventory")
	}
	return v, v.Validate()
}

// BootstrapModules is called by the app before identity creation. A previous
// installation with a device identity retains the services it had before upgrade.
func (s *Store) BootstrapModules() error {
	minimal, _ := json.Marshal(features.Default(false))
	full, _ := json.Marshal(features.Default(true))
	if _, err := s.DB.Exec("INSERT OR IGNORE INTO preferences(key,value) SELECT ?,CASE WHEN EXISTS(SELECT 1 FROM identity) THEN ? ELSE ? END", inventoryKey, string(full), string(minimal)); err != nil {
		return err
	}
	return s.AdoptModules()
}
func (s *Store) Modules() (features.Inventory, error) {
	raw, ok, err := s.Preference(inventoryKey)
	if err != nil {
		return features.Inventory{}, err
	}
	if !ok {
		return features.Default(true), nil
	} // legacy CLI deployments
	return decodeInventory(raw)
}
func (s *Store) ModuleEnabled(id string) bool {
	v, err := s.Modules()
	return err == nil && v.Has(id)
}

func (s *Store) ChangeModules(ids []string, enable, restore bool, revision uint64) (features.Inventory, error) {
	var v features.Inventory
	tx, err := s.DB.Begin()
	if err != nil {
		return v, err
	}
	defer tx.Rollback()
	full, _ := json.Marshal(features.Default(true))
	if _, err = tx.Exec("INSERT OR IGNORE INTO preferences(key,value) VALUES(?,?)", inventoryKey, string(full)); err != nil {
		return v, err
	}
	var raw string
	if err = tx.QueryRow("SELECT value FROM preferences WHERE key=?", inventoryKey).Scan(&raw); err != nil {
		return v, err
	}
	old, readErr := decodeInventory(raw)
	if revision != 0 && revision != old.Revision {
		return v, errors.New("services changed on this device, refresh and try again")
	}
	if restore {
		var backup string
		if err = tx.QueryRow("SELECT value FROM preferences WHERE key=?", inventoryKey+".backup").Scan(&backup); err != nil {
			return v, errors.New("no service backup available")
		}
		v, err = decodeInventory(backup)
		if err != nil {
			return v, err
		}
		v.Revision = max(old.Revision, v.Revision) + 1
	} else {
		if readErr != nil {
			return v, readErr
		}
		v, err = old.Change(ids, enable)
		if err != nil {
			return v, err
		}
		// On a server this is the owner's own choice: no device's add-on takes it back.
		if needs, err := readServerNeeds(tx); err == nil && len(needs.Added) > 0 {
			for _, id := range ids {
				needs.Added = without(needs.Added, id)
			}
			if err = putPreference(tx, serverNeedsKey, needs); err != nil {
				return v, err
			}
		}
	}
	if readErr == nil {
		if _, err = tx.Exec("INSERT OR REPLACE INTO preferences(key,value) VALUES(?,?)", inventoryKey+".backup", raw); err != nil {
			return v, err
		}
	}
	data, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	if _, err = tx.Exec("UPDATE preferences SET value=? WHERE key=?", string(data), inventoryKey); err != nil {
		return v, err
	}
	if err = tx.Commit(); err != nil {
		return v, err
	}
	s.NotifyModules()
	return v, nil
}

const adoptedKey = "modules.adopted.v1"

// AdoptModules turns on, once, an add-on that was split off one this device already uses: the
// Covey MCP, which was part of Agents. The owner's later choice is kept.
func (s *Store) AdoptModules() error {
	if _, done, err := s.Preference(adoptedKey); done || err != nil {
		return err
	}
	_, saved, err := s.Preference(inventoryKey)
	if err != nil {
		return err
	}
	if v, err := s.Modules(); err != nil {
		return err
	} else if saved && v.Has("agents") && !v.Has("mcp") {
		if _, err = s.ChangeModules([]string{"mcp"}, true, false, 0); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec("INSERT OR REPLACE INTO preferences(key,value) VALUES(?,?)", adoptedKey, `["mcp"]`)
	return err
}

const monitorPermissionPrefix = "monitor.allow.v1."

func (s *Store) MonitorAccess(peer string, update *bool) (bool, error) {
	return s.shareReceiveAccess(peer, monitorPermissionPrefix, update)
}
