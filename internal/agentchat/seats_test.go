// Tests for seats: sign-ins grouped under the account whose limits they share, naming another seat, one warm-up per account, and a cloud holder that never uses sign-ins.
package agentchat

import (
	"context"
	"errors"
	"path/filepath"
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

func TestCloudHolderNeverUsesSignins(t *testing.T) {
	m, _ := newTestManager(t)
	s := m.Settings()
	s.Role = RoleCloud
	if err := m.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if m.Settings().WarmupsEnabled() || m.Settings().SmokeEnabled() {
		t.Fatal("a cloud holder must not warm up or run checks")
	}
	if q := m.accountQuotaAge(context.Background(), "codex", "x", 0); q.Error == "" {
		t.Fatal("a cloud holder must not read limits")
	}
	if _, err := m.Create(CreateRequest{Provider: "codex", Cwd: t.TempDir(), Prompt: "hi"}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("chat on a cloud holder: %v", err)
	}
	if _, err := m.StartSeat(func(string) (AgyLogin, error) { return AgyLogin{}, nil }, "codex", "x"); err == nil {
		t.Fatal("a cloud holder must not sign in")
	}
	s.Role = "server"
	if err := m.SaveSettings(s); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("unknown role saved: %v", err)
	}
}
