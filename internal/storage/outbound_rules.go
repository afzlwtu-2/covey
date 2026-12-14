// Stores per-device outbound connection rules using versioned local preferences.
package storage

import "context"

const outboundRulePrefix = "network-outbound-v1:"

// OutboundBlocked reports whether the device or the specific feature has a deny rule.
func (s *Store) OutboundBlocked(ctx context.Context, peer, feature string) (bool, error) {
	prefix := outboundRulePrefix + peer + ":"
	var blocked bool
	err := s.DB.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM preferences WHERE key IN (?,?))", prefix+"all", prefix+feature).Scan(&blocked)
	return blocked, err
}

// SetOutboundBlocked changes exactly one rule. Allow restores the default for that rule.
func (s *Store) SetOutboundBlocked(ctx context.Context, peer, feature string, blocked bool) error {
	key := outboundRulePrefix + peer + ":" + feature
	if blocked {
		_, err := s.DB.ExecContext(ctx, "INSERT OR IGNORE INTO preferences(key,value) VALUES(?, 'deny')", key)
		return err
	}
	_, err := s.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", key)
	return err
}

// CountOutboundBlocked returns how many per-device outbound deny rules are currently active.
func (s *Store) CountOutboundBlocked(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM preferences WHERE key LIKE ?", outboundRulePrefix+"%").Scan(&n)
	return n, err
}
