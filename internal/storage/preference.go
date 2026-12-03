package storage

import (
	"database/sql"
	"errors"
)

// Preference reads one raw preference value.
func (s *Store) Preference(key string) (string, bool, error) {
	var v string
	err := s.DB.QueryRow("SELECT value FROM preferences WHERE key=?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

// SetPreference writes one raw preference value.
func (s *Store) SetPreference(key, value string) error {
	_, err := s.DB.Exec("INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, value)
	return err
}
