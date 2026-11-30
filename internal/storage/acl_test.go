package storage

import (
	"context"
	"devicebridge/protocol"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACLTrustedTagVsNonTrustedDefaultDeny(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	trustedID := strings.Repeat("a", 64)
	untrustedID := strings.Repeat("b", 64)
	guestID := strings.Repeat("c", 64)
	for _, p := range []struct {
		id, name string
	}{{trustedID, "Trusted Laptop"}, {untrustedID, "Other Box"}, {guestID, "Guest Phone"}} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?, 'paired', 0)`, p.id, p.name); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Export("home", t.TempDir()); err != nil {
		t.Fatal(err)
	}

	if _, err := s.SetPeerTags(ctx, trustedID, []string{"trusted"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPeerTags(ctx, guestID, []string{"tag:guest"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveACLPolicy(ctx, PresetTrustedACLPolicy(nil)); err != nil {
		t.Fatal(err)
	}

	// Trusted device can access all resources even without legacy per-peer toggles.
	if err := s.Authorized(trustedID, "home", "read", 128); err != nil {
		t.Fatalf("trusted file read denied: %v", err)
	}
	if acc, err := s.AgentSSHAccess(ctx, trustedID, ""); err != nil || !acc.Allowed {
		t.Fatalf("trusted ssh denied: acc=%+v err=%v", acc, err)
	}
	if ok, err := s.TextShareAccess(trustedID, nil); err != nil || !ok {
		t.Fatalf("trusted text share denied: ok=%v err=%v", ok, err)
	}
	if ok, err := s.TermuxFilesAccess(trustedID, nil); err != nil || !ok {
		t.Fatalf("trusted termux files denied: ok=%v err=%v", ok, err)
	}

	// Non-trusted device is denied everything under Tailscale-style default-deny,
	// even if a legacy file grant exists.
	if _, err := s.DB.Exec(`INSERT INTO grants(peer,root,browse,read,expires,quota) VALUES(?,'home',1,1,?,100000)`, untrustedID, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := s.Authorized(untrustedID, "home", "browse", 0); err != ErrDenied {
		t.Fatalf("untrusted browse = %v, want ErrDenied", err)
	}
	if acc, err := s.AgentSSHAccess(ctx, untrustedID, "request"); err != nil || acc.Allowed {
		t.Fatalf("untrusted ssh = %+v, want denied", acc)
	}
	if _, err := s.ReceiveText(untrustedID, protocol.TextShareRequest{ID: strings.Repeat("1", 32), Text: "hi"}); err != ErrDenied {
		t.Fatalf("untrusted text receive = %v, want ErrDenied", err)
	}

	// Guest tag gets only browse + share:text, not read or ssh.
	if err := s.Authorized(guestID, "home", "browse", 0); err != nil {
		t.Fatalf("guest browse denied: %v", err)
	}
	if err := s.Authorized(guestID, "home", "read", 10); err != ErrDenied {
		t.Fatalf("guest read = %v, want ErrDenied", err)
	}
	if _, err := s.ReceiveText(guestID, protocol.TextShareRequest{ID: strings.Repeat("2", 32), Text: "hello"}); err != nil {
		t.Fatalf("guest text receive denied: %v", err)
	}
	if acc, err := s.AgentSSHAccess(ctx, guestID, ""); err != nil || acc.Allowed {
		t.Fatalf("guest ssh = %+v, want denied", acc)
	}
}

func TestACLGroupsExplicitDenyOverridesAcceptAndRevokeCleans(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	peerID := strings.Repeat("d", 64)
	if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?, 'paired', 0)`, peerID, "Dev"); err != nil {
		t.Fatal(err)
	}
	policy := ACLPolicy{
		Version: 1,
		Enabled: true,
		Groups:  map[string][]string{"group:dev": {peerID}},
		Rules: []ACLRule{
			{ID: "allow-dev", Action: "accept", Src: []string{"group:dev"}, Dst: []string{"*"}},
			{ID: "block-ssh", Action: "deny", Src: []string{"peer:" + peerID}, Dst: []string{"ssh"}},
		},
	}
	if _, err := s.SaveACLPolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	eval, err := s.EvaluatePeerACL(ctx, peerID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range eval.Decisions {
		if d.Resource == "ssh" && d.Allowed {
			t.Fatal("explicit deny did not override group accept for ssh")
		}
		if d.Resource == "files:read" && !d.Allowed {
			t.Fatalf("group:dev should allow files:read: %+v", d)
		}
	}

	if err := s.Revoke(peerID); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.ACLPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Groups["group:dev"]) != 0 {
		t.Fatalf("revoke did not remove peer from ACL groups: %+v", loaded.Groups)
	}
}

func TestACLRuleIDsGroupsAndDesktopAccess(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	viewer := strings.Repeat("d", 64)
	other := strings.Repeat("e", 64)
	for _, id := range []string{viewer, other} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?, 'paired', 0)`, id, id[:4]); err != nil {
			t.Fatal(err)
		}
	}

	// Twelve unnamed rules get distinct IDs instead of colliding after ten.
	var rules []ACLRule
	for range 12 {
		rules = append(rules, ACLRule{Src: []string{"*"}, Dst: []string{"share:text"}})
	}
	rules[3].ID = "rule-5"
	saved, err := s.SaveACLPolicy(ctx, ACLPolicy{Rules: rules})
	if err != nil {
		t.Fatalf("unnamed rules rejected: %v", err)
	}
	seen := map[string]bool{}
	for _, r := range saved.Rules {
		if seen[r.ID] {
			t.Fatalf("duplicate generated rule id %s", r.ID)
		}
		seen[r.ID] = true
	}

	// Rules cannot name an undefined group, and a used group cannot be deleted.
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Rules: []ACLRule{{ID: "g", Src: []string{"group:missing"}, Dst: []string{"*"}}}}); err == nil {
		t.Fatal("rule with an undefined group was accepted")
	}
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Groups: map[string][]string{"group:admins": {viewer}}, Rules: []ACLRule{{ID: "admins", Src: []string{"group:admins"}, Dst: []string{"desktop:view"}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetACLGroup(ctx, "admins", nil, true); err == nil {
		t.Fatal("deleting a group used by a rule was allowed")
	}

	// With ACL off, remote desktop stays denied until the owner grants a level.
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if level, err := s.DesktopAccess(ctx, viewer); err != nil || level != DesktopNone {
		t.Fatalf("desktop with ACL off and no grant = %q, %v", level, err)
	}
	if err := s.SetDesktopAccess(ctx, viewer, DesktopView); err != nil {
		t.Fatal(err)
	}
	if level, _ := s.DesktopAccess(ctx, viewer); level != DesktopView {
		t.Fatalf("granted view, got %q", level)
	}
	if err := s.SetDesktopAccess(ctx, viewer, "admin"); err == nil {
		t.Fatal("invalid desktop level accepted")
	}

	// With ACL on, the policy decides; control implies view.
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Enabled: true, Rules: []ACLRule{
		{ID: "control", Src: []string{"peer:" + viewer}, Dst: []string{"desktop:control"}},
		{ID: "view", Src: []string{"peer:" + other}, Dst: []string{"desktop:view"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if level, _ := s.DesktopAccess(ctx, viewer); level != DesktopControl {
		t.Fatalf("desktop:control rule gave %q", level)
	}
	if level, _ := s.DesktopAccess(ctx, other); level != DesktopView {
		t.Fatalf("desktop:view rule gave %q", level)
	}
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Enabled: true, Rules: []ACLRule{
		{ID: "all", Src: []string{"*"}, Dst: []string{"desktop"}},
		{ID: "no-control", Action: ACLActionDeny, Src: []string{"peer:" + other}, Dst: []string{"desktop:control"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if level, _ := s.DesktopAccess(ctx, other); level != DesktopView {
		t.Fatalf("deny control should leave view, got %q", level)
	}

	// Removing the peer drops its grant.
	if err := s.RemovePeer(viewer); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.DB.QueryRow("SELECT COUNT(*) FROM preferences WHERE key=?", desktopAccessPrefix+viewer).Scan(&n)
	if n != 0 {
		t.Fatal("desktop grant survived peer removal")
	}
}
