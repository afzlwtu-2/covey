// Checks that a profile the owner marked "no more seats" is reported so the app hides + Seat.
package agentchat

import "testing"

func TestNoMoreSeatsPreference(t *testing.T) {
	m, _ := newTestManager(t)
	list := m.Accounts(false)
	if len(list) == 0 {
		t.Skip("no accounts in the test manager")
	}
	a := list[0]
	for _, x := range list {
		if x.NoMoreSeats {
			t.Fatalf("no_more_seats set without the owner: %+v", x)
		}
	}
	off := false
	set := m.Settings()
	if set.Accounts == nil {
		set.Accounts = map[string]AccountPrefs{}
	}
	set.Accounts[accountKey(a.Provider, a.Account)] = AccountPrefs{MoreSeats: &off}
	if err := m.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	for _, x := range m.Accounts(false) {
		if x.Provider == a.Provider && x.Account == a.Account && !x.NoMoreSeats {
			t.Fatalf("more_seats=false not reported: %+v", x)
		}
	}
}
