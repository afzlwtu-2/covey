// Tests for seats: sign-ins grouped under the account whose limits they share, naming another seat, one warm-up per account, and a server agent that is a full agent with warm-ups off until chosen.
package agentchat

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSeatsGroupSigninsOfOneAccount(t *testing.T) {
	m, _ := newTestManager(t)
	for _, n := range []string{"gymfi", "gymfi-2", "work"} {
		writeFile(t, filepath.Join(m.signinDir("codex", n), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	}
	if err := m.setSeat("codex", "gymfi-2", seatMeta{Account: "gymfi"}); err != nil {
		t.Fatal(err)
	}
	got := map[string]Account{}
	for _, a := range m.accountList(context.Background()) {
		if a.Provider == "codex" {
			got[a.Account] = a
		}
	}
	if a := got["gymfi"]; a.SeatAccount != "gymfi" || a.Seat != 1 || a.Seats != 2 {
		t.Fatalf("gymfi: %+v", a)
	}
	if a := got["gymfi-2"]; a.SeatAccount != "gymfi" || a.Seat != 2 || a.Seats != 2 || a.SeatID == "" {
		t.Fatalf("gymfi-2: %+v", a)
	}
	if a := got["work"]; a.SeatAccount != "work" || a.Seat != 1 || a.Seats != 1 {
		t.Fatalf("work: %+v", a)
	}

	// The next seat skips names already taken.
	name, err := m.nextSeatName("codex", "gymfi")
	if err != nil || name != "gymfi-3" {
		t.Fatalf("next seat: %q %v", name, err)
	}

	// Only one seat of an account is due a warm-up.
	due := []dueWarmup{{a: got["gymfi"]}}
	if !warmingAccount(due, got["gymfi-2"]) || warmingAccount(due, got["work"]) {
		t.Fatal("seats of one account must share one warm-up")
	}

	// Forgetting a seat makes the sign-in its own account again.
	if err := m.setSeat("codex", "gymfi-2", seatMeta{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.seatMetas()[leaseKey("codex", "gymfi-2")]; ok {
		t.Fatal("seat record kept after forgetting it")
	}
}

func TestStartSeatRecordsTheAccountAndUndoesOnFailure(t *testing.T) {
	m, _ := newTestManager(t)
	writeFile(t, filepath.Join(m.signinDir("claude", "ch"), ".credentials.json"), `{"claudeAiOauth":{"accessToken":"x"}}`)
	var asked string
	_, err := m.StartSeat(func(name string) (AgyLogin, error) {
		asked = name
		return AgyLogin{ID: "x"}, nil
	}, "claude", "ch")
	if err != nil || asked != "ch-2" {
		t.Fatalf("seat name %q, err %v", asked, err)
	}
	if meta := m.seatMetas()[leaseKey("claude", "ch-2")]; meta.Account != "ch" || meta.ID == "" {
		t.Fatalf("seat record: %+v", meta)
	}
	boom := errors.New("cancelled")
	if _, err := m.StartSeat(func(string) (AgyLogin, error) { return AgyLogin{}, boom }, "claude", "ch-2"); !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	if _, ok := m.seatMetas()[leaseKey("claude", "ch-3")]; ok {
		t.Fatal("a failed seat sign-in left its record")
	}
}

// A server agent (owner, 2026-12-16) shows its seats like any device but its account warm-ups
// start off, and since 2026-12-17 it is custody only (hub_custody_test.go: it runs no agent
// program at all). Settings written by installs before then ("cloud") load as a server agent.
func TestServerAgentRoleAndWarmupDefaults(t *testing.T) {
	m, _ := newTestManager(t)
	writeFile(t, filepath.Join(m.signinDir("codex", "gymfi"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	warmup := func() (warm, can bool) {
		for _, a := range m.accountList(context.Background()) {
			if a.Provider == "codex" && a.Account == "gymfi" {
				return a.Warmup, a.CanWarmup
			}
		}
		t.Fatal("codex/gymfi is not listed")
		return false, false
	}
	if warm, can := warmup(); runtime.GOOS != "android" && (!warm || !can) {
		t.Fatal("a laptop's account warm-up must default on")
	}

	// An install from before the server agent wrote role "cloud": it loads as a server agent.
	writeFile(t, m.settingsFile(), `{"role":"cloud","interaction":"attended"}`)
	s := m.Settings()
	if !s.ServerAgent() || s.Interaction != ModeAttended {
		t.Fatalf("old cloud settings: %+v", s)
	}
	if warm, can := warmup(); warm || can {
		t.Fatalf("a server agent starts no warm-up (%v, %v)", warm, can)
	}
	if !s.WarmupsEnabled() && runtime.GOOS != "android" {
		t.Fatal("the global switch must stay on")
	}
	if !s.SmokeEnabled() && runtime.GOOS != "android" {
		t.Fatal("the protocol-check setting is unchanged by the role")
	}

	// "server" is stored as the compatible "cloud"; unknown roles are refused.
	s = m.Settings()
	s.Role = "server"
	if err := m.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if got := m.Settings().Role; got != RoleServer {
		t.Fatalf("stored role %q", got)
	}
	s.Role = "relay"
	if err := m.SaveSettings(s); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("unknown role saved: %v", err)
	}
}
