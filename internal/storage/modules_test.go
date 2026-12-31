// Exercise clean installation, identity-preserving migration and transactional service recovery.
package storage_test

import (
	"covey/internal/auth"
	"covey/internal/storage"
	"path/filepath"
	"testing"
)

func TestServiceMigration(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "device")
		s, err := storage.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if upgrade {
			if _, err = auth.Load(s, "legacy"); err != nil {
				t.Fatal(err)
			}
		}
		if err = s.BootstrapModules(); err != nil {
			t.Fatal(err)
		}
		if s.ModuleEnabled("share") != upgrade {
			t.Fatal("initial choice")
		}
		id, err := auth.Load(s, "paired")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.ChangeModules([]string{"share.receive"}, true, false, 1); err != nil {
			t.Fatal(err)
		}
		if _, err = s.ChangeModules([]string{"share.receive"}, false, false, 1); err == nil {
			t.Fatal("stale write")
		}
		if _, err = s.ChangeModules([]string{"share"}, false, false, 2); err == nil {
			t.Fatal("removed dependency")
		}
		if err = s.SetPreference("modules.v1", "{"); err != nil {
			t.Fatal(err)
		}
		if s.ModuleEnabled("share") {
			t.Fatal("corrupt inventory allowed a service")
		}
		if _, err = s.ChangeModules(nil, false, true, 0); err != nil {
			t.Fatal(err)
		}
		s.Close()
		s, err = storage.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.BootstrapModules(); err != nil {
			t.Fatal(err)
		}
		check, err := auth.Load(s, "")
		if err != nil || check.ID != id.ID || s.ModuleEnabled("share") != upgrade {
			t.Fatal("lost existing identity or settings")
		}
		s.Close()
	}
}

func TestAgentsUsersGetTheCoveyMCPOnce(t *testing.T) {
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.BootstrapModules(); err != nil || s.ModuleEnabled("mcp") {
		t.Fatalf("a new device has it: %v", err)
	}
	// A device from before: Agents on, never asked about the split.
	if _, err = s.ChangeModules([]string{"agents"}, true, false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec("DELETE FROM preferences WHERE key=?", "modules.adopted.v1"); err != nil {
		t.Fatal(err)
	}
	if err = s.AdoptModules(); err != nil || !s.ModuleEnabled("mcp") {
		t.Fatalf("not taken over: %v", err)
	}
	if _, err = s.ChangeModules([]string{"mcp"}, false, false, 0); err != nil {
		t.Fatal(err)
	}
	if err = s.AdoptModules(); err != nil || s.ModuleEnabled("mcp") {
		t.Fatalf("the owner's choice was undone: %v", err)
	}
}
