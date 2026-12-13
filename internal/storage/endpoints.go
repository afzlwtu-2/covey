// Keeps the cached peer endpoints honest: an endpoint that refused a connection is dropped, and
// a verified one replaces the older ports its host used (an agent listens on one port per address).
package storage

import (
	"net"
)

// ForgetEndpoint drops a cached endpoint of peer on every network, after it refused a
// connection (nothing listens there any more).
func (s *Store) ForgetEndpoint(peer, endpoint string) error {
	_, err := s.DB.Exec("DELETE FROM endpoints WHERE peer=? AND endpoint=?", peer, endpoint)
	return err
}

// ForgetOtherPorts drops peer's cached endpoints on the same host as endpoint but another
// port, after endpoint was verified: the agent has moved to that port.
func (s *Store) ForgetOtherPorts(peer, endpoint string) error {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil {
		return err
	}
	recs, err := s.EndpointRecords(peer)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if h, _, e := net.SplitHostPort(r.Endpoint); e == nil && h == host && r.Endpoint != endpoint {
			if err := s.ForgetEndpoint(peer, r.Endpoint); err != nil {
				return err
			}
		}
	}
	return nil
}
