// Tests that every signed-in seat is lendable to a paired device without a per-seat lend switch, that a signed-out sign-in is not, that only paired devices borrow, and that settings files with the old lend list still load.
package agentchat

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func lendsSeat(m *Manager, provider, name string) bool {
	return slices.ContainsFunc(m.Lendables(), func(l Lendable) bool { return l.Provider == provider && l.Name == name })
}

// A paired device borrows any signed-in seat; there is no lend list to turn on first.
func TestPairedDeviceBorrowsSeatWithoutLendSwitch(t *testing.T) {
	ctx := context.Background()
	laptop, _ := newTestManager(t)
	phone, _ := newTestManager(t)
	writeFile(t, filepath.Join(laptop.signinDir("claude", "work"), signinCredential("claude")),
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	if !lendsSeat(laptop, "claude", "work") {
		t.Fatalf("a signed-in seat is not offered: %+v", laptop.Lendables())
	}
	for _, a := range laptop.accountList(ctx) {
		if a.Provider == "claude" && a.Account == "work" && !a.Lendable {
			t.Fatalf("the Agents list marks a signed-in seat as not lendable: %+v", a)
		}
	}
	phone.PeerJSON = peerJSONTo(laptop, "phone")
	b, err := phone.acquireSignin(ctx, Borrow{Provider: "claude", Name: "work", Peer: "laptop", PeerName: "laptop"})
	if err != nil {
		t.Fatalf("a paired device could not borrow without a lend switch: %v", err)
	}
	if to := laptop.lentTo("claude", "work"); to != "phone" {
		t.Fatalf("lent to %q", to)
	}
	// One holder per seat: a second device is refused while the phone holds it.
	tablet, _ := newTestManager(t)
	tablet.PeerJSON = peerJSONTo(laptop, "tablet")
	if _, err := tablet.acquireSignin(ctx, Borrow{Provider: "claude", Name: "work", Peer: "laptop"}); err == nil {
		t.Fatal("a second device borrowed a seat that is already lent")
	}
	if err := phone.returnSignin(ctx, "claude", b.Local); err != nil {
		t.Fatal(err)
	}
	if to := laptop.lentTo("claude", "work"); to != "" {
		t.Fatalf("still lent to %q after the return", to)
	}
}

// A request without a paired caller (the server sets the peer only for paired devices that
// hold the agent grant) never gets a seat.
func TestUnpairedCallerCannotBorrow(t *testing.T) {
	laptop, _ := newTestManager(t)
	writeFile(t, filepath.Join(laptop.signinDir("codex", "work"), signinCredential("codex")), `{"tokens":{"access_token":"x"}}`)
	for _, action := range []string{"take", "hold"} {
		if _, err := laptop.Lend("codex", "work", "", "", LendRequest{Action: action, Lease: newID()}); err == nil {
			t.Fatalf("%s without a paired caller succeeded", action)
		}
	}
	if l := laptop.leases()[leaseKey("codex", "work")]; l.active() {
		t.Fatalf("a lease was recorded: %+v", l)
	}
}

// A seat is a signed-in sign-in: one without credentials, or one whose last limits read
// asked to sign in again, is neither offered nor lent.
func TestSignedOutSigninCannotBeLent(t *testing.T) {
	ctx := context.Background()
	laptop, _ := newTestManager(t)
	phone, _ := newTestManager(t)
	phone.PeerJSON = peerJSONTo(laptop, "phone")

	// Signed out: the sign-in's folder is left but holds no credentials.
	if err := os.MkdirAll(laptop.signinDir("claude", "gone"), 0o700); err != nil {
		t.Fatal(err)
	}
	if lendsSeat(laptop, "claude", "gone") {
		t.Fatal("a sign-in without credentials is offered")
	}
	if _, err := phone.acquireSignin(ctx, Borrow{Provider: "claude", Name: "gone", Peer: "laptop"}); err == nil {
		t.Fatal("a sign-in without credentials was lent")
	}

	// Signed out at the provider: the credentials are there, but the limits read said so.
	writeFile(t, filepath.Join(laptop.signinDir("claude", "stale"), signinCredential("claude")),
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	laptop.quotaMu.Lock()
	laptop.quotas[accountKey("claude", "stale")] = Quota{Provider: "claude", Error: "Not logged in · Please run /login"}
	laptop.quotaMu.Unlock()
	if lendsSeat(laptop, "claude", "stale") {
		t.Fatal("a signed-out sign-in is offered")
	}
	_, err := phone.acquireSignin(ctx, Borrow{Provider: "claude", Name: "stale", Peer: "laptop"})
	if err == nil || !strings.Contains(err.Error(), "does not lend") {
		t.Fatalf("a signed-out sign-in was lent: %v", err)
	}
	if _, err := laptop.Lend("claude", "stale", "phone", "phone", LendRequest{Action: "take"}); err == nil {
		t.Fatal("a signed-out sign-in was lent for a timed lease")
	}

	// Signed in again: it is a seat and can be lent.
	laptop.quotaMu.Lock()
	laptop.quotas[accountKey("claude", "stale")] = Quota{Provider: "claude"}
	laptop.quotaMu.Unlock()
	if _, err := phone.acquireSignin(ctx, Borrow{Provider: "claude", Name: "stale", Peer: "laptop"}); err != nil {
		t.Fatalf("a signed-in seat was refused: %v", err)
	}
}

// Settings saved by an older Covey still carry the per-seat lend list: they load, and the
// list neither limits nor widens what is lent.
func TestOldLendSettingStillLoads(t *testing.T) {
	m, _ := newTestManager(t)
	writeFile(t, m.settingsFile(), `{"lend":["claude/other","codex/~default"],"answer_after":90,"workspaces":["Personal"]}`)
	writeFile(t, filepath.Join(m.signinDir("claude", "work"), signinCredential("claude")),
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	set := m.Settings()
	if set.AnswerAfter != 90 || len(set.Workspaces) != 1 {
		t.Fatalf("settings with the old lend list did not load: %+v", set)
	}
	if !lendsSeat(m, "claude", "work") || lendsSeat(m, "claude", "other") {
		t.Fatalf("lendables follow the old list: %+v", m.Lendables())
	}
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(m.settingsFile()); strings.Contains(string(b), `"lend"`) {
		t.Fatalf("the old lend list was saved again: %s", b)
	}
}
