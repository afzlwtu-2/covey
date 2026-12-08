package storage

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func accessStore(t *testing.T) (*Store, string, string) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, id := range []string{a, b} {
		if _, err := s.DB.Exec(`INSERT INTO peers(id,name,status,expires) VALUES(?,?, 'paired', 0)`, id, id[:4]); err != nil {
			t.Fatal(err)
		}
	}
	return s, a, b
}

func TestDeviceAccessDecidesForThatDeviceOnly(t *testing.T) {
	s, a, b := accessStore(t)
	ctx := context.Background()
	// With rules off, remote desktop is closed in the evaluation too (the app reads it).
	if ev, err := s.EvaluatePeerACL(context.Background(), a); err != nil {
		t.Fatal(err)
	} else {
		for _, d := range ev.Decisions {
			if (d.Resource == "desktop:view" || d.Resource == "desktop:control") && d.Allowed {
				t.Fatalf("%s shown as allowed with rules off and no grant", d.Resource)
			}
		}
	}
	// Nothing is set: rules are off, so every paired device keeps today's access.
	if enabled, ok, err := s.CheckPeerACL(ctx, a, "files:read"); err != nil || enabled || !ok {
		t.Fatalf("default: enabled=%v ok=%v err=%v", enabled, ok, err)
	}
	if _, err := s.SetPeerAccess(ctx, a, []string{"files:read", "ssh", "desktop:control"}); err != nil {
		t.Fatal(err)
	}
	allowed := func(peer, res string) bool {
		_, ok, err := s.CheckPeerACL(ctx, peer, res)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for _, res := range []string{"files:read", "files:browse", "ssh", "desktop:control", "desktop:view"} {
		if !allowed(a, res) {
			t.Errorf("%s should be allowed (reading implies browsing, control implies viewing, ssh runs commands)", res)
		}
	}
	for _, res := range []string{"share:file", "sync"} {
		if allowed(a, res) {
			t.Errorf("%s must stay off for a device that was not granted it", res)
		}
	}
	// The other device is untouched.
	if !allowed(b, "share:file") || !allowed(b, "files:read") {
		t.Fatal("setting one device changed another")
	}
	if level, _ := s.DesktopAccess(ctx, a); level != DesktopControl {
		t.Fatalf("remote desktop level = %q", level)
	}
	ev, err := s.EvaluatePeerACL(ctx, a)
	if err != nil || !ev.Explicit || !ev.Enabled {
		t.Fatalf("evaluation: %+v %v", ev, err)
	}
}

func TestExplicitAccessBeatsRulesAndResetRestoresThem(t *testing.T) {
	s, a, _ := accessStore(t)
	ctx := context.Background()
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Enabled: true, Rules: []ACLRule{{ID: "all", Src: []string{"*"}, Dst: []string{"*"}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPeerAccess(ctx, a, []string{"share:text"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.CheckPeerACL(ctx, a, "ssh"); ok {
		t.Fatal("a rule that allows everything overrode the device's own access")
	}
	if err := s.ResetPeerAccess(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.CheckPeerACL(ctx, a, "ssh"); !ok {
		t.Fatal("reset did not hand the device back to the rules")
	}
}

func TestStartingAccessKeepsWhatWasAllowed(t *testing.T) {
	s, a, _ := accessStore(t)
	ctx := context.Background()
	if err := s.SetDesktopAccess(ctx, a, DesktopView); err != nil {
		t.Fatal(err)
	}
	// The terminal counts as allowed today only once the owner approved this device.
	if _, err := s.AgentSSHAccess(ctx, a, "allow"); err != nil {
		t.Fatal(err)
	}
	acc, err := s.StartPeerAccess(ctx, a)
	if err != nil || !acc.Explicit {
		t.Fatalf("start: %+v %v", acc, err)
	}
	for _, want := range []string{"files:read", "ssh", "share:file", "desktop:view"} {
		if !slices.Contains(acc.Resources, want) {
			t.Errorf("starting from today's access lost %s: %v", want, acc.Resources)
		}
	}
	if slices.Contains(acc.Resources, "desktop:control") {
		t.Errorf("starting must not add control: %v", acc.Resources)
	}
	// The legacy remote desktop switch edits the explicit grant in place.
	if err := s.SetDesktopAccess(ctx, a, DesktopNone); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.PeerAccess(ctx, a); slices.Contains(got.Resources, "desktop:view") || !slices.Contains(got.Resources, "ssh") {
		t.Fatalf("desktop off should only drop desktop: %v", got.Resources)
	}
}

func TestAccessRejectsUnknownScopesAndUnpairedDevices(t *testing.T) {
	s, a, _ := accessStore(t)
	ctx := context.Background()
	if _, err := s.SetPeerAccess(ctx, a, []string{"everything"}); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if _, err := s.SetPeerAccess(ctx, strings.Repeat("c", 64), []string{"ssh"}); err == nil {
		t.Fatal("unknown device accepted")
	}
}

// A device that has not been approved for a terminal is refused by the agent
// (ssh_approval_required), so the access list must not show it as allowed.
func TestTerminalShownOffUntilApproved(t *testing.T) {
	s, a, _ := accessStore(t)
	ctx := context.Background()
	shown := func() bool {
		ev, err := s.EvaluatePeerACL(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ev.Decisions {
			if d.Resource == "ssh" {
				return d.Allowed
			}
		}
		t.Fatal("no ssh decision")
		return false
	}
	enforced := func() bool {
		acc, err := s.AgentSSHAccess(ctx, a, "")
		if err != nil {
			t.Fatal(err)
		}
		return acc.Allowed
	}
	if shown() || enforced() {
		t.Fatalf("fresh pairing: shown=%v enforced=%v, both must be off", shown(), enforced())
	}
	// Following the card (off then on) writes an explicit grant that the agent honors.
	if _, err := s.StartPeerAccess(ctx, a); err != nil {
		t.Fatal(err)
	}
	if pa, _ := s.PeerAccess(ctx, a); slices.Contains(pa.Resources, "ssh") {
		t.Fatal("starting a grant must not turn the terminal on by itself")
	}
	cur, _ := s.PeerAccess(ctx, a)
	if _, err := s.SetPeerAccess(ctx, a, append(cur.Resources, "ssh")); err != nil {
		t.Fatal(err)
	}
	if !shown() || !enforced() {
		t.Fatalf("after the grant: shown=%v enforced=%v, both must be on", shown(), enforced())
	}
	// The legacy approval still counts when no explicit grant exists.
	if err := s.ResetPeerAccess(ctx, a); err != nil {
		t.Fatal(err)
	}
	if shown() || enforced() {
		t.Fatal("reset must drop the terminal again")
	}
	if _, err := s.AgentSSHAccess(ctx, a, "allow"); err != nil {
		t.Fatal(err)
	}
	if !shown() || !enforced() {
		t.Fatalf("legacy approval: shown=%v enforced=%v", shown(), enforced())
	}
}

func TestTerminalSwitchWorksWhateverDecides(t *testing.T) {
	s, a, b := accessStore(t)
	ctx := context.Background()
	// Rules off and no grant: the owner's approval decides.
	if got, err := s.SetAgentSSHAccess(ctx, a, true); err != nil || !got.Allowed {
		t.Fatalf("approval: %+v %v", got, err)
	}
	// A grant without the terminal used to overrule the switch.
	if _, err := s.SetPeerAccess(ctx, a, []string{"files:read"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SetAgentSSHAccess(ctx, a, true); err != nil || !got.Allowed {
		t.Fatalf("grant: %+v %v", got, err)
	}
	if acc, _ := s.PeerAccess(ctx, a); !slices.Contains(acc.Resources, "ssh") || !slices.Contains(acc.Resources, "files:read") {
		t.Fatalf("grant should gain ssh and keep files: %v", acc.Resources)
	}
	if got, err := s.SetAgentSSHAccess(ctx, a, false); err != nil || got.Allowed {
		t.Fatalf("deny: %+v %v", got, err)
	}
	if acc, _ := s.PeerAccess(ctx, a); slices.Contains(acc.Resources, "ssh") || !slices.Contains(acc.Resources, "files:read") {
		t.Fatalf("deny should drop only ssh: %v", acc.Resources)
	}
	// Rules that deny the terminal: the switch gives this device its own grant.
	if _, err := s.SaveACLPolicy(ctx, ACLPolicy{Enabled: true, Rules: []ACLRule{{ID: "files", Src: []string{"*"}, Dst: []string{"files:read"}}}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SetAgentSSHAccess(ctx, b, true); err != nil || !got.Allowed {
		t.Fatalf("rules: %+v %v", got, err)
	}
	if acc, _ := s.PeerAccess(ctx, b); !acc.Explicit || !slices.Contains(acc.Resources, "ssh") {
		t.Fatalf("rules: grant %+v", acc)
	}
}

func TestRetiredScopesLoadAndDrop(t *testing.T) {
	s, a, _ := accessStore(t)
	ctx := context.Background()
	// A grant and a group saved before the Agents tab was removed still name its scopes.
	raw := `["files:read","agents","notify"]`
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?)", peerAccessPrefix+a, raw); err != nil {
		t.Fatal(err)
	}
	acc, err := s.PeerAccess(ctx, a)
	if err != nil || slices.Contains(acc.Resources, "agents") || slices.Contains(acc.Resources, "notify") ||
		!slices.Contains(acc.Resources, "files:read") {
		t.Fatalf("grant = %+v, %v", acc, err)
	}
	if _, err := s.SetPeerAccess(ctx, a, []string{"ssh", "agents"}); err != nil {
		t.Fatalf("a retired scope must not fail a save: %v", err)
	}
	policy, err := sanitizeACLPolicy(ACLPolicy{Version: 1, Enabled: true, Rules: []ACLRule{
		{ID: "old", Action: ACLActionAccept, Src: []string{"*"}, Dst: []string{"agents", "notify"}},
		{ID: "mixed", Action: ACLActionAccept, Src: []string{"*"}, Dst: []string{"notify", "ssh"}},
	}})
	if err != nil || len(policy.Rules) != 1 || policy.Rules[0].ID != "mixed" || !slices.Equal(policy.Rules[0].Dst, []string{"ssh"}) {
		t.Fatalf("policy = %+v, %v", policy, err)
	}
}
