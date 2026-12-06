package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTerminalUsageCountsSavedDevicesAndClearsOnRemoval(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	host, err := s.SaveSSHHost(ctx, SSHHost{
		Version: 1, Name: "fixture", Host: "10.0.0.5", Port: 22, User: "owner", Fingerprint: "SHA256:fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"unknown", host.ID, host.ID} {
		if err := s.RecordTerminalUse(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	usage, err := s.TerminalUsage(ctx)
	if err != nil || len(usage) != 1 || usage[host.ID].Count != 2 || usage[host.ID].Last <= 0 {
		t.Fatalf("got usage %v, error %v", usage, err)
	}
	if err := s.RemoveSSHHost(ctx, host.ID); err != nil {
		t.Fatal(err)
	}
	if usage, err = s.TerminalUsage(ctx); err != nil || len(usage) != 0 {
		t.Fatalf("removed host still counted: %v, %v", usage, err)
	}
}
