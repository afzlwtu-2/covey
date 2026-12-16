// Tests for seats: sign-ins grouped under the account whose limits they share, naming another seat, one warm-up per account, and a server agent that is a full agent with warm-ups off until chosen.
package agentchat

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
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

// A server agent (owner, 2026-12-16) is a full agent without a UI: it runs chats, reads limits
// and signs in seats; only its 5-hour warm-ups start off, per account, until the owner turns
// them on. Settings written by installs before then ("cloud") load as a server agent.
func TestServerAgentIsAFullAgentWithWarmupsOff(t *testing.T) {
	m, _ := newTestManager(t)
	writeFile(t, filepath.Join(m.signinDir("codex", "gymfi"), "auth.json"), `{"tokens":{"access_token":"x"}}`)
	warmup := func() bool {
		for _, a := range m.accountList(context.Background()) {
			if a.Provider == "codex" && a.Account == "gymfi" {
				if !a.CanWarmup {
					t.Fatalf("account cannot warm up: %+v", a)
				}
				return a.Warmup
			}
		}
		t.Fatal("codex/gymfi is not listed")
		return false
	}
	if runtime.GOOS != "android" && !warmup() {
		t.Fatal("a laptop's account warm-up must default on")
	}

	// An install from before the server agent wrote role "cloud": it loads as a server agent.
	writeFile(t, m.settingsFile(), `{"role":"cloud","interaction":"attended"}`)
	s := m.Settings()
	if !s.ServerAgent() || s.Interaction != ModeAttended {
		t.Fatalf("old cloud settings: %+v", s)
	}
	if warmup() {
		t.Fatal("a server agent's account warm-up must default off")
	}
	if !s.WarmupsEnabled() && runtime.GOOS != "android" {
		t.Fatal("the global switch must stay on so one account can be turned on")
	}
	if !s.SmokeEnabled() && runtime.GOOS != "android" {
		t.Fatal("protocol checks must run on a server agent like on any computer")
	}
	on := true
	s.Accounts = map[string]AccountPrefs{accountKey("codex", "gymfi"): {Warmup: &on}}
	if err := m.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if !warmup() {
		t.Fatal("the owner turned this account's warm-up on")
	}

	// Limit reads, chats and seat sign-ins are not refused because of the role.
	if q := m.accountQuotaAge(context.Background(), "codex", "gymfi", 0); strings.Contains(q.Error, "cloud") || strings.Contains(q.Error, "server") {
		t.Fatalf("limit read refused: %q", q.Error)
	}
	if _, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Prompt: "hi"}); err != nil {
		t.Fatalf("chat refused on a server agent: %v", err)
	}
	boom := errors.New("signing in")
	if _, err := m.StartSeat(func(string) (AgyLogin, error) { return AgyLogin{}, boom }, "codex", "gymfi"); !errors.Is(err, boom) {
		t.Fatalf("a server agent must sign in seats: %v", err)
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
