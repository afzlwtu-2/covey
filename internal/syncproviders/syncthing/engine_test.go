package syncthing

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitEngineWithoutPATHAndInvalidOverride(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "libcovey_sync.so")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'syncthing v2.1.7\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("COVEY_SYNCTHING_BINARY", bin)
	info, err := Open(t.TempDir()).Inspect(context.Background())
	if err != nil || !info.Installed || info.Version != "v2.1.7" {
		t.Fatalf("explicit app engine: %+v %v", info, err)
	}
	t.Setenv("COVEY_SYNCTHING_BINARY", "relative-engine")
	if _, err := engineBinary(); err == nil {
		t.Fatal("accepted a relative engine override")
	}
	t.Setenv("COVEY_SYNCTHING_BINARY", filepath.Join(t.TempDir(), "missing"))
	if _, err := engineBinary(); err == nil {
		t.Fatal("invalid override silently fell back to PATH")
	}
}

func TestAbsentPackagedEngineIsNotInstalled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "libcovey_sync.so")
	t.Setenv("COVEY_SYNCTHING_BINARY", path)
	p := Open(dir)
	info, err := p.Inspect(context.Background())
	if err != nil || info.Installed || info.Prepared {
		t.Fatalf("missing engine: %+v %v", info, err)
	}
	if _, err := p.Prepare(context.Background()); err == nil {
		t.Fatal("prepared a missing engine")
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Inspect(context.Background()); err == nil {
		t.Fatal("permission failure mistaken for an absent package")
	}
}
