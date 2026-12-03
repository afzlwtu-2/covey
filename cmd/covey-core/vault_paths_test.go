package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVaultPathOverlap(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "Vault")
	if err := os.MkdirAll(filepath.Join(vaultDir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(vaultDir, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target string
		inside bool
	}{
		{vaultDir, true},
		{filepath.Join(vaultDir, "d"), true},
		{filepath.Join(link, "d"), true},
		{base, false},
		{filepath.Join(base, "Vault2"), false},
	} {
		if got := within(tc.target, vaultDir); got != tc.inside {
			t.Fatalf("within(%s) = %v", tc.target, got)
		}
	}
	if !overlaps(base, vaultDir) {
		t.Fatal("a folder holding the vault must count as overlapping")
	}
}
