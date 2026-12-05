package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"covey/internal/storage"
	"covey/internal/transfer"
)

func writePullPolicy(t *testing.T, path, value string) {
	t.Helper()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestPullRecoveryHonorsPeerAndGlobalRouteSettings(t *testing.T) {
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	peer := strings.Repeat("a", 64)
	if err := s.TrustOutbound(peer, "fixture", "paired"); err != nil {
		t.Fatal(err)
	}
	cfg := storage.Connection{
		Transport: "lan", FallbackApproved: true, RemoteApproved: true,
		TailnetEndpoint: "100.64.0.5:8731", FallbackTransports: []string{"lan"},
	}
	if _, err := s.Connection(peer, &cfg); err != nil {
		t.Fatal(err)
	}
	c := command{state: s, selectedTransport: "lan"}
	if _, _, err := c.reconnectPull(t.Context(), pullRoutes{}, peer, "tailnet", ""); err == nil ||
		!strings.Contains(err.Error(), "excluded") {
		t.Fatalf("recovery ignored the peer's fallback list: %v", err)
	}
	cfg.FallbackTransports = []string{"lan", "tailnet"}
	if _, err := s.Connection(peer, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NetworkPolicy(t.Context(), map[string]bool{"network_tailnet": false}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.reconnectPull(t.Context(), pullRoutes{}, peer, "tailnet", ""); err == nil ||
		!strings.Contains(err.Error(), "disabled") {
		t.Fatalf("recovery ignored the global transport policy: %v", err)
	}
}

func TestTailnetPullRequiresActiveHandleRegardlessOfCost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pull-a")
	policy := pullPolicy{snapshot: path}
	writePullPolicy(t, path, `{"tailnet_handle":"100","tailnet_cost":"metered"}`)
	if handle, err := policy.allowTailnet(); err != nil || handle != "100" {
		t.Fatalf("handle should be allowed regardless of metered cost: %s %v", handle, err)
	}
	writePullPolicy(t, path, `{"tailnet_handle":"101"}`)
	if handle, err := policy.allowTailnet(); err != nil || handle != "101" {
		t.Fatalf("handle without cost metadata should be allowed: %s %v", handle, err)
	}
	writePullPolicy(t, path, `{"metered_approved":true}`)
	if _, err := policy.allowTailnet(); !errors.Is(err, transfer.ErrRouteChanged) {
		t.Fatalf("missing handle should remain unavailable: %v", err)
	}
}

func TestHandleChangePausesAnOpenTailnetDownload(t *testing.T) {
	policy := pullPolicy{snapshot: filepath.Join(t.TempDir(), "pull")}
	writePullPolicy(t, policy.snapshot, `{"tailnet_handle":"100"}`)
	parent, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	attempt, release, err := policy.guard(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	writePullPolicy(t, policy.snapshot, `{"tailnet_handle":"101"}`)
	<-attempt.Done()
	if err := context.Cause(attempt); !errors.Is(err, transfer.ErrRouteChanged) {
		t.Fatalf("expected the active stream to pause for route change, got %v", err)
	}
	writePullPolicy(t, policy.snapshot, `{"tailnet_handle":"102"}`)
	if handle, err := policy.allowTailnet(); err != nil || handle != "102" {
		t.Fatalf("new handle should resume without metered approval: %s %v", handle, err)
	}
}
