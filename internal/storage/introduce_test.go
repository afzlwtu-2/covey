package storage

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func introStore(t *testing.T) (*Store, string, string) {
	t.Helper()
	s, a, b := accessStore(t) // a = the phone (introducer), b = another paired device
	return s, a, b
}

func TestOnlyAnExplicitGrantMayIntroduce(t *testing.T) {
	s, phone, _ := introStore(t)
	ctx := context.Background()
	x := strings.Repeat("d", 64)
	if _, _, err := s.AddIntroducedPeer(ctx, phone, x, "tablet", []string{"files:browse"}, ""); err == nil {
		t.Fatal("a device with no introduce grant introduced someone")
	}
	// Rules that allow everything must not grant it either.
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Enabled: true, Rules: []ACLRule{{ID: "all", Src: []string{"*"}, Dst: []string{"*"}}}}); err != nil {
		t.Fatal(err)
	}
	if s.MayIntroduce(ctx, phone) {
		t.Fatal("ACL rules granted the right to introduce")
	}
	if _, err := s.SetPeerAccess(ctx, phone, []string{"files:read", "introduce"}); err != nil {
		t.Fatal(err)
	}
	if !s.MayIntroduce(ctx, phone) {
		t.Fatal("explicit grant ignored")
	}
}

func TestIntroducedDeviceGetsAtMostTheIntroducersAccess(t *testing.T) {
	s, phone, _ := introStore(t)
	ctx := context.Background()
	if err := s.Export("docs", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("INSERT INTO grants(peer,root,browse,read,expires,quota) VALUES(?,?,1,1,?,?)", phone, "docs", time.Now().Add(time.Hour).Unix(), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPeerAccess(ctx, phone, []string{"files:read", "share:text", "introduce"}); err != nil {
		t.Fatal(err)
	}
	x := strings.Repeat("d", 64)
	// The phone asks for more than it holds (terminal, desktop, and the right to introduce).
	granted, already, err := s.AddIntroducedPeer(ctx, phone, x, "tablet", []string{"files:read", "ssh", "desktop:control", "introduce", "share:text"}, "owner")
	if err != nil || already {
		t.Fatalf("granted=%v already=%v err=%v", granted, already, err)
	}
	if !slices.Equal(granted, []string{"files:browse", "files:read", "share:text"}) && !slices.Equal(granted, []string{"files:read", "share:text"}) {
		t.Fatalf("granted %v", granted)
	}
	if slices.Contains(granted, "ssh") || slices.Contains(granted, "introduce") || slices.Contains(granted, "desktop:control") {
		t.Fatalf("the introduced device got more than the introducer holds: %v", granted)
	}
	if p, _ := s.Peer(x); p.Status != "paired" || p.Name != "tablet" {
		t.Fatalf("peer %+v", p)
	}
	if s.MayIntroduce(ctx, x) {
		t.Fatal("the right to introduce was handed on")
	}
	if err = s.Authorized(x, "docs", "read", 1); err != nil {
		t.Fatalf("file grant not copied: %v", err)
	}
	if by := s.IntroducedBy(ctx, x); by != phone {
		t.Fatalf("introduced by %q", by)
	}
	if g, _ := s.PeerGroup(ctx, x); g != "owner" {
		t.Fatalf("group %q", g)
	}
	// Introducing again changes nothing.
	if _, already, err = s.AddIntroducedPeer(ctx, phone, x, "tablet", []string{"ssh"}, ""); err != nil || !already {
		t.Fatalf("already=%v err=%v", already, err)
	}
	if acc, _ := s.PeerAccess(ctx, x); slices.Contains(acc.Resources, "ssh") {
		t.Fatal("a repeated introduction widened the access")
	}
}

func TestIntroductionCannotOverrideRevocationOrRemoveDirectPeers(t *testing.T) {
	s, phone, other := introStore(t)
	ctx := context.Background()
	if _, err := s.SetPeerAccess(ctx, phone, []string{"introduce"}); err != nil {
		t.Fatal(err)
	}
	gone := strings.Repeat("e", 64)
	if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?, 'revoked', 0)`, gone, "old"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddIntroducedPeer(ctx, phone, gone, "old", nil, ""); err == nil {
		t.Fatal("a revoked device was re-paired by an introduction")
	}
	if _, _, err := s.AddIntroducedPeer(ctx, phone, "not-an-id", "x", nil, ""); err == nil {
		t.Fatal("invalid id accepted")
	}
	// Remove only works on what this introducer introduced.
	if err := s.RemoveIntroducedPeer(ctx, phone, other); err == nil {
		t.Fatal("removed a device the owner paired directly")
	}
	x := strings.Repeat("d", 64)
	if _, _, err := s.AddIntroducedPeer(ctx, phone, x, "tablet", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveIntroducedPeer(ctx, phone, x); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Peer(x); err == nil {
		t.Fatal("introduction not taken back")
	}
	if by := s.IntroducedBy(ctx, x); by != "" {
		t.Fatalf("marker left behind: %q", by)
	}
}
