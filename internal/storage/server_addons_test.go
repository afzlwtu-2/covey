// Checks what a server keeps for its devices: shared parts, the owner's own choices, unpaired devices, reading permission and which installations start bare.
package storage

import (
	"covey/internal/features"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func serverStore(t *testing.T, peers ...string) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "server"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if bare, err := s.StartBareServer(); err != nil || !bare {
		t.Fatal(bare, err)
	}
	for _, id := range peers {
		if err := s.TrustOutbound(id, id[:4], "paired"); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestServerPartsFollowEveryDevice(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	s := serverStore(t, a, b)
	step := func(what string, u ServerNeedsUpdate, want ...string) {
		t.Helper()
		inv, _, err := s.UpdateServerNeeds(u)
		if err != nil {
			t.Fatal(what, err)
		}
		saved, err := s.Modules()
		if err != nil || !slices.Equal(inv.Enabled, saved.Enabled) || !slices.Equal(saved.Enabled, append([]string{}, want...)) {
			t.Fatalf("%s: %v, saved %v, want %v (%v)", what, inv.Enabled, saved.Enabled, want, err)
		}
	}
	files := []string{"files", "files.host", "files.receive"}
	step("first device", ServerNeedsUpdate{Device: a, Wants: []string{"files", "voice", "later-addon"}}, files...)
	step("second device", ServerNeedsUpdate{Device: b, Wants: []string{"files"}}, files...)
	step("one leaves", ServerNeedsUpdate{Device: a}, files...)
	step("both left", ServerNeedsUpdate{Device: b})

	step("owner adds", ServerNeedsUpdate{On: []string{"terminal"}}, "terminal")
	step("a device uses it", ServerNeedsUpdate{Device: a, Wants: []string{"terminal"}}, "terminal")
	step("and stops", ServerNeedsUpdate{Device: a}, "terminal")
	step("owner removes", ServerNeedsUpdate{Off: []string{"terminal"}})

	step("in use", ServerNeedsUpdate{Device: a, Wants: []string{"terminal"}}, "terminal")
	step("owner turns it off", ServerNeedsUpdate{Off: []string{"terminal"}})
	step("a repeat does not bring it back", ServerNeedsUpdate{Device: a, Wants: []string{"terminal"}})
	step("another device does", ServerNeedsUpdate{Device: b, Wants: []string{"terminal"}}, "terminal")
	if err := s.Revoke(b); err != nil {
		t.Fatal(err)
	}
	step("the other device still has it", ServerNeedsUpdate{}, "terminal")
	if err := s.Revoke(a); err != nil {
		t.Fatal(err)
	}
	step("no paired device is left", ServerNeedsUpdate{})
	if _, _, err := s.UpdateServerNeeds(ServerNeedsUpdate{Device: a, Wants: []string{"files"}}); err == nil {
		t.Fatal("a revoked device added services")
	}
}

func TestServerReadingsPermissionComesAndGoesWithMonitoring(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	s := serverStore(t, a, b)
	on := true
	if _, err := s.MonitorAccess(b, &on); err != nil {
		t.Fatal(err)
	}
	may := func(id string) bool { ok, _ := s.MonitorAccess(id, nil); return ok }
	for _, id := range []string{a, b} {
		if _, _, err := s.UpdateServerNeeds(ServerNeedsUpdate{Device: id, Wants: []string{"monitor"}}); err != nil || !may(id) {
			t.Fatal(err)
		}
	}
	for _, id := range []string{a, b} {
		if _, _, err := s.UpdateServerNeeds(ServerNeedsUpdate{Device: id}); err != nil {
			t.Fatal(err)
		}
	}
	if may(a) || !may(b) {
		t.Fatal("only the permission that came with the add-on may leave with it")
	}
}

func TestOnlyANewServerStartsBare(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "used"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := strings.Repeat("a", 64)
	if err := s.TrustOutbound(a, "laptop", "paired"); err != nil {
		t.Fatal(err)
	}
	if bare, err := s.StartBareServer(); err != nil || bare || !s.ModuleEnabled("vaults") {
		t.Fatal("a device already in use lost its services", err)
	}
	// Its services were there before any device asked, so they stay when the device needs none.
	for _, wants := range [][]string{{"files", "agents"}, nil} {
		if inv, _, err := s.UpdateServerNeeds(ServerNeedsUpdate{Device: a, Wants: wants}); err != nil || !slices.Equal(inv.Enabled, features.Default(true).Enabled) {
			t.Fatal(inv, err)
		}
	}
}

func TestALocalChoiceOnAServerOutlivesTheDevice(t *testing.T) {
	a := strings.Repeat("a", 64)
	s := serverStore(t, a)
	if _, _, err := s.UpdateServerNeeds(ServerNeedsUpdate{Device: a, Wants: []string{"terminal"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeModules([]string{"terminal"}, true, false, 0); err != nil {
		t.Fatal(err)
	}
	if inv, _, err := s.UpdateServerNeeds(ServerNeedsUpdate{Device: a}); err != nil || !inv.Has("terminal") {
		t.Fatal(inv, err)
	}
}
