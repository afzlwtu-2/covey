package storage

import (
	"context"
	"time"
)

const terminalUsagePrefix = "terminal-usage-v1:"

type TerminalUsage struct {
	Count int64 `json:"count"`
	Last  int64 `json:"last"`
}

// RecordTerminalUse counts only terminals opened against a currently saved host or paired peer.
func (s *Store) RecordTerminalUse(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO preferences(key,value)
		SELECT ?, json_object('count',1,'last',?)
		WHERE EXISTS (SELECT 1 FROM peers WHERE id=? AND status='paired')
			OR EXISTS (SELECT 1 FROM preferences WHERE key=?)
		ON CONFLICT(key) DO UPDATE SET value=json_object(
			'count', json_extract(preferences.value,'$.count')+1,
			'last', max(json_extract(preferences.value,'$.last'), json_extract(excluded.value,'$.last')))
	`, terminalUsagePrefix+id, time.Now().Unix(), id, "ssh-host-v1:"+id)
	return err
}

func (s *Store) TerminalUsage(ctx context.Context) (map[string]TerminalUsage, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT substr(key,?), json_extract(value,'$.count'), json_extract(value,'$.last')
		FROM preferences WHERE key GLOB 'terminal-usage-v1:*'
	`, len(terminalUsagePrefix)+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]TerminalUsage{}
	for rows.Next() {
		var id string
		var usage TerminalUsage
		if err := rows.Scan(&id, &usage.Count, &usage.Last); err != nil {
			return nil, err
		}
		result[id] = usage
	}
	return result, rows.Err()
}
