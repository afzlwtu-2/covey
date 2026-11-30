package protocol

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestInvitationCodeMatchesSharedFixture(t *testing.T) {
	const want = "db1-qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u7u3pDK4DAqDIJqMpkQAAH"
	inv := Invitation{
		Version: 1, ID: strings.Repeat("aa", 32), Name: "Private display name",
		Token:       base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("\xbb", 32))),
		Expires:     time.Date(2035, 1, 1, 0, 0, 0, 0, time.UTC),
		LANEndpoint: "192.168.50.9:43210", TailnetEndpoint: "100.64.0.7:8731",
	}
	code, err := InvitationCode(inv)
	if err != nil || code != want || len(code) != 108 {
		t.Fatalf("compact code length = %d, error = %v", len(code), err)
	}
	decoded, err := ParseInvitation([]byte("  " + code + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Name != "" || decoded.ID != inv.ID || decoded.Token != inv.Token ||
		decoded.LANEndpoint != inv.LANEndpoint || decoded.TailnetEndpoint != inv.TailnetEndpoint ||
		!decoded.Expires.Equal(inv.Expires) {
		t.Fatal("compact code did not preserve the required invitation fields")
	}

	legacy, err := json.Marshal(inv)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err = ParseInvitation(legacy)
	if err != nil || decoded != inv {
		t.Fatalf("legacy invitation did not round-trip: %v", err)
	}

	if _, err := ParseInvitation([]byte(code + "=")); err == nil {
		t.Fatal("accepted noncanonical encoding")
	}
	inv.TailnetEndpoint = "192.168.50.9:8731"
	if _, err := InvitationCode(inv); err == nil {
		t.Fatal("accepted a non-Tailscale address in the Tailscale footer")
	}
}
