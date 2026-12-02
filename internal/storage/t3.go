package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
)

const t3Preference = "t3-v1"

// T3Settings describes this device's T3 Code agent server (the Agents tab's daemon).
// Enabled means a server was set up here; Share lets paired devices use it over Covey
// (off by default). The bearer token Covey uses lives in STATE/t3/token, not here.
type T3Settings struct {
	Enabled bool   `json:"enabled"`
	Share   bool   `json:"share"`
	BaseDir string `json:"base_dir,omitempty"`
	Bin     string `json:"bin,omitempty"`
}

func (s *Store) T3Settings(ctx context.Context) (T3Settings, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", t3Preference).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return T3Settings{}, nil
	}
	if err != nil {
		return T3Settings{}, err
	}
	var out T3Settings
	return out, json.Unmarshal([]byte(raw), &out)
}

func (s *Store) SaveT3Settings(ctx context.Context, in T3Settings) (T3Settings, error) {
	if in.BaseDir != "" && !filepath.IsAbs(in.BaseDir) {
		return T3Settings{}, errors.New("T3 data directory must be an absolute path")
	}
	if in.Bin != "" && !filepath.IsAbs(in.Bin) {
		return T3Settings{}, errors.New("T3 program must be an absolute path")
	}
	b, _ := json.Marshal(in)
	_, err := s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", t3Preference, string(b))
	return in, err
}
