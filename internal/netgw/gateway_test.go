// Exercises outbound rules at the gateway before a transport can open a stream.
package netgw

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"covey/internal/storage"
	"covey/internal/transport"
)

func TestDialChecksRulesBeforeProvider(t *testing.T) {
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetOutboundBlocked(t.Context(), "a", "chat", true); err != nil {
		t.Fatal(err)
	}
	open := func(context.Context, transport.Candidate) (net.Conn, error) {
		conn, peer := net.Pipe()
		peer.Close()
		return conn, nil
	}
	try := func(peer, feature, route string, blocked bool) {
		t.Helper()
		conn, err := Dial(WithFeature(t.Context(), feature), s, transport.Candidate{DeviceID: peer, Transport: route}, open)
		if conn != nil {
			conn.Close()
		}
		if blocked && (conn != nil || !errors.Is(err, ErrBlocked)) || !blocked && (conn == nil || err != nil) {
			t.Fatalf("%s/%s/%s blocked=%v: conn=%v, err=%v", peer, feature, route, blocked, conn, err)
		}
	}
	try("a", "chat", "lan", true)
	try("a", "files", "lan", false)
	try("b", "chat", "lan", false)
	if err := s.SetOutboundBlocked(t.Context(), "a", All, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOutboundBlocked(t.Context(), "a", "chat", false); err != nil {
		t.Fatal(err)
	}
	try("a", "chat", "relay", true)
	if err := s.SetOutboundBlocked(t.Context(), "a", All, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NetworkPolicy(t.Context(), map[string]bool{"network_direct": false}); err != nil {
		t.Fatal(err)
	}
	try("a", "chat", "direct-lan-v1", true)
	try("a", "chat", "relay", false)
}
