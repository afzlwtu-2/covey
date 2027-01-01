// Tests which sign-ins Covey offers to sign in again when their limits fail to read.
package agentchat

import (
	"context"
	"strings"
	"testing"
)

func TestSignInAgainOffers(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	cases := []struct {
		a    Account
		want bool
	}{
		{Account{Provider: "codex"}, true},                                              // the device's own Codex
		{Account{Provider: "claude"}, true},                                             // the device's own Claude Code
		{Account{Provider: "agy"}, false},                                               // Antigravity's own is in the keyring
		{Account{Provider: "codex", Account: "gem", Covey: true}, true},                 // a sign-in Covey holds
		{Account{Provider: "codex", Account: "work"}, false},                            // a login wrapper
		{Account{Provider: "codex", Account: "b", Covey: true, LentTo: "phone"}, false}, // lent out
		{Account{Provider: "qwen"}, true},
		{Account{Provider: "qwen", Seatless: true}, false}, // it runs on an API key
		{Account{Provider: "codex", Account: "c", BorrowedFrom: "laptop"}, false},
	}
	for _, c := range cases {
		if got := m.canSignInAgain(c.a); got != c.want {
			t.Errorf("%+v: %v, want %v", c.a, got, c.want)
		}
	}
	for _, msg := range []string{"failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized", "Not logged in · Please run /login"} {
		if !signInError(msg) {
			t.Errorf("not a sign-in error: %q", msg)
		}
	}
	if signInError("this Claude sign-in does not report usage limits") {
		t.Error("a missing readout asks for a sign-in")
	}
	// Only Claude Code, Codex and Qwen Code sign their own folder in again; a new sign-in needs a name.
	for _, c := range []struct {
		provider string
		again    bool
	}{{"agy", true}, {"codex", false}, {"qwen", false}} {
		if _, err := m.StartSignin(context.Background(), c.provider, "", c.again); err == nil || !strings.Contains(err.Error(), "account name") {
			t.Errorf("%s again=%v: %v", c.provider, c.again, err)
		}
	}
}
