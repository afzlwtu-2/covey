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
