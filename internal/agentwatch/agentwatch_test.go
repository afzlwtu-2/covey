// Tests chat-alert subscriptions.
package agentwatch

import (
	"os"
	"testing"
)

func TestSubscriptions(t *testing.T) {
	state := t.TempDir()
	if _, err := SetSubscriber(state, "phone", "Phone", On); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSubscriber(state, "tablet", "Tablet", Paused); err != nil {
		t.Fatal(err)
	}
	if got := ActiveSubscribers(state); len(got) != 1 || got[0] != "phone" {
		t.Fatalf("%v", got)
	}
	if _, err := SetSubscriber(state, "phone", "", "sometimes"); err != ErrState {
		t.Fatal(err)
	}
	if _, err := SetSubscriber(state, "phone", "", Off); err != nil {
		t.Fatal(err)
	}
	if got := Subscribers(state); len(got) != 1 || got["tablet"].Name != "Tablet" {
		t.Fatalf("%v", got)
	}
	if FollowState(state, "laptop") != Off {
		t.Fatal("following a device never subscribed to")
	}
	if st, _ := os.Stat(subscribersPath(state)); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}
