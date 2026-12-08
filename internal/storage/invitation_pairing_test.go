package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func invitationStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestInvitationTokenPairsWithoutASecondApproval(t *testing.T) {
	s := invitationStore(t)
	if err := s.Export("shared", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	id, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if err := s.NewInvite("secret", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	paired, err := s.RequestPairByInvitation("secret", id, "phone")
	if err != nil || !paired {
		t.Fatalf("paired=%v err=%v", paired, err)
	}
	if p, _ := s.Peer(id); p.Status != "paired" {
		t.Fatalf("status %q, want paired", p.Status)
	}
	// A device paired in the app starts with every service off.
	if acc, err := s.PeerAccess(context.Background(), id); err != nil || !acc.Explicit || len(acc.Resources) != 0 {
		t.Fatalf("access after pairing = %+v %v, want explicit and empty", acc, err)
	}
	if err = s.Authorized(id, "shared", "read", 1); err == nil {
		t.Fatal("files were readable before the owner turned them on")
	}
	// Turning files on needs no second grant: the invitation granted the exported roots.
	if _, err = s.SetPeerAccess(context.Background(), id, []string{"files:read"}); err != nil {
		t.Fatal(err)
	}
	if err = s.Authorized(id, "shared", "read", 1); err != nil {
		t.Fatalf("the invitation did not grant the exported root: %v", err)
	}
	var action string
	if err = s.DB.QueryRow("SELECT action FROM audit WHERE peer=? ORDER BY rowid DESC LIMIT 1", id).Scan(&action); err != nil || action != "pair_approved_by_invitation" {
		t.Fatalf("audit %q %v", action, err)
	}
	// Single use: a replayed token pairs nobody.
	if paired, err = s.RequestPairByInvitation("secret", other, "intruder"); err == nil || paired {
		t.Fatalf("replayed token accepted: paired=%v err=%v", paired, err)
	}
	if _, err = s.Peer(other); err == nil {
		t.Fatal("replay left a peer behind")
	}
}

func TestExpiredOrUnknownInvitationPairsNobody(t *testing.T) {
	s := invitationStore(t)
	if err := s.NewInvite("old", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"old", "never-issued"} {
		id := strings.Repeat("c", 64)
		if paired, err := s.RequestPairByInvitation(token, id, "phone"); err == nil || paired {
			t.Fatalf("%s: paired=%v err=%v", token, paired, err)
		}
		if _, err := s.Peer(id); err == nil {
			t.Fatalf("%s left a peer behind", token)
		}
	}
}

func TestManualInvitationStaysPendingUntilApproved(t *testing.T) {
	s := invitationStore(t)
	id := strings.Repeat("d", 64)
	if err := s.NewInvite("manual", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkInviteManual("manual"); err != nil {
		t.Fatal(err)
	}
	paired, err := s.RequestPairByInvitation("manual", id, "phone")
	if err != nil || paired {
		t.Fatalf("manual invitation: paired=%v err=%v", paired, err)
	}
	if p, _ := s.Peer(id); p.Status != "pending" {
		t.Fatalf("status %q, want pending", p.Status)
	}
	if err = s.Approve(id, nil, time.Minute, 1); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Peer(id); p.Status != "paired" {
		t.Fatalf("status %q after approval", p.Status)
	}
	// Install over SSH has no screen to turn services on: no explicit grant is written.
	if acc, err := s.PeerAccess(context.Background(), id); err != nil || acc.Explicit {
		t.Fatalf("manual approval wrote a grant: %+v %v", acc, err)
	}
	var n int
	_ = s.DB.QueryRow("SELECT COUNT(*) FROM preferences WHERE key LIKE ?", inviteManualPrefix+"%").Scan(&n)
	if n != 0 {
		t.Fatalf("manual marker kept after use: %d", n)
	}
}

func TestInvitationDoesNotOverrideARevokedOrExistingPeer(t *testing.T) {
	s := invitationStore(t)
	id := strings.Repeat("e", 64)
	if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?, 'revoked', 0)`, id, "gone"); err != nil {
		t.Fatal(err)
	}
	if err := s.NewInvite("again", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if paired, err := s.RequestPairByInvitation("again", id, "gone"); err == nil || paired {
		t.Fatalf("revoked peer re-paired by a token: paired=%v err=%v", paired, err)
	}
	if p, _ := s.Peer(id); p.Status != "revoked" {
		t.Fatalf("status %q, want revoked", p.Status)
	}
}
