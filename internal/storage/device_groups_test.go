package storage

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestBuiltInGroupsAndPlacement(t *testing.T) {
	s, a, _ := accessStore(t)
	ctx := context.Background()
	groups, err := s.DeviceGroups(ctx)
	if err != nil || len(groups) != 3 || groups[0].ID != GroupOwner || !groups[2].Hidden {
		t.Fatalf("groups %+v %v", groups, err)
	}
	if err := s.SetPeerGroup(ctx, a, GroupSupport); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.PeerGroup(ctx, a); g != GroupSupport {
		t.Fatalf("group %q", g)
	}
	acc, _ := s.PeerAccess(ctx, a)
	if !acc.Explicit || slices.Contains(acc.Resources, "ssh") || !slices.Contains(acc.Resources, "desktop:view") {
		t.Fatalf("support access %+v", acc)
	}
	// The owner group is a full grant, terminal included.
	if err := s.SetPeerGroup(ctx, a, GroupOwner); err != nil {
		t.Fatal(err)
	}
	if acc, _ = s.PeerAccess(ctx, a); !slices.Contains(acc.Resources, "ssh") || !slices.Contains(acc.Resources, "desktop:control") {
		t.Fatalf("owner access %+v", acc)
	}
	if err := s.SetPeerGroup(ctx, a, "nope"); err == nil {
		t.Fatal("unknown group accepted")
	}
	if err := s.SetPeerGroup(ctx, strings.Repeat("c", 64), GroupOwner); err == nil {
		t.Fatal("unknown device accepted")
	}
}

func TestCustomGroupLifecycle(t *testing.T) {
	s, a, b := accessStore(t)
	ctx := context.Background()
	g, err := s.SaveDeviceGroup(ctx, DeviceGroup{ID: "family", Name: "Family", Access: []string{"files:read", "share:file"}})
	if err != nil || g.Builtin {
		t.Fatalf("%+v %v", g, err)
	}
	if _, err = s.SaveDeviceGroup(ctx, DeviceGroup{ID: "dup", Name: "family"}); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err = s.SaveDeviceGroup(ctx, DeviceGroup{ID: "bad", Name: "Bad", Access: []string{"everything"}}); err == nil {
		t.Fatal("unknown scope accepted")
	}
	for _, id := range []string{a, b} {
		if err = s.SetPeerGroup(ctx, id, "family"); err != nil {
			t.Fatal(err)
		}
	}
	// Editing a group updates its members.
	if _, err = s.SaveDeviceGroup(ctx, DeviceGroup{ID: "family", Name: "Family", Access: []string{"share:text"}}); err != nil {
		t.Fatal(err)
	}
	acc, _ := s.PeerAccess(ctx, b)
	if !slices.Equal(acc.Resources, []string{"share:text"}) {
		t.Fatalf("member access %+v", acc)
	}
	if err = s.DeleteDeviceGroup(ctx, GroupOwner); err == nil {
		t.Fatal("built-in group removed")
	}
	if err = s.DeleteDeviceGroup(ctx, "family"); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.PeerGroup(ctx, a); g != "" {
		t.Fatalf("member kept removed group %q", g)
	}
	// They keep the access they had.
	if acc, _ = s.PeerAccess(ctx, a); !acc.Explicit {
		t.Fatal("ungrouped member lost its access")
	}
	groups, _ := s.DeviceGroups(ctx)
	if len(groups) != 3 {
		t.Fatalf("groups after delete: %+v", groups)
	}
}

func TestBuiltInGroupEditsKeepTheirMeaning(t *testing.T) {
	s, _, _ := accessStore(t)
	ctx := context.Background()
	g, err := s.SaveDeviceGroup(ctx, DeviceGroup{ID: GroupHidden, Name: "Out of sight", Hidden: false, Access: []string{"share:text"}})
	if err != nil || !g.Builtin || !g.Hidden {
		t.Fatalf("%+v %v", g, err)
	}
	groups, _ := s.DeviceGroups(ctx)
	if groups[2].Name != "Out of sight" || !groups[2].Hidden || len(groups) != 3 {
		t.Fatalf("%+v", groups)
	}
}

func TestSSHOnlyHostCanBeGrouped(t *testing.T) {
	s, _, _ := accessStore(t)
	ctx := context.Background()
	h, err := s.SaveSSHHost(ctx, SSHHost{Version: 1, Name: "vm", Host: "10.0.0.9", Port: 22, User: "me", Fingerprint: "SHA256:abc"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetPeerGroup(ctx, h.ID, GroupHidden); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.PeerGroup(ctx, h.ID); g != GroupHidden {
		t.Fatalf("group %q", g)
	}
	if acc, _ := s.PeerAccess(ctx, h.ID); acc.Explicit {
		t.Fatal("an SSH-only host has no access grant to set")
	}
}
