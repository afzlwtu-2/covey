// Tests for operator grants: tokens bound to a device, scopes, expiry, limits and revocation.
package opgrant

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGrantIsBoundToItsDeviceScopeAndTime(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	s := Open(dir)
	s.now = func() time.Time { return now }
	token, g, err := s.Issue("laptop", "chat1", []string{ScopeBrowser}, time.Hour)
	if err != nil || token == "" || g.Hash == token {
		t.Fatalf("issue: %v %#v", err, g)
	}
	if _, err := s.Check(token, "laptop", ScopeBrowser); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Check(token, "other-device", ScopeBrowser); !errors.Is(err, ErrNoGrant) {
		t.Fatalf("another device used the token: %v", err)
	}
	if _, err := s.Check(token, "laptop", ScopePorts); !errors.Is(err, ErrScope) {
		t.Fatalf("scope not checked: %v", err)
	}
	if _, err := s.Check(token+"x", "laptop", ""); !errors.Is(err, ErrNoGrant) {
		t.Fatalf("wrong token accepted: %v", err)
	}
	// Only the hash is kept on disk, 0600.
	b, _ := os.ReadFile(filepath.Join(dir, "operator-grants.json"))
	if len(b) == 0 || containsString(string(b), token) {
		t.Fatal("token stored in plain text")
	}
	if st, _ := os.Stat(filepath.Join(dir, "operator-grants.json")); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	// Survives a restart, then expires.
	s2 := Open(dir)
	s2.now = func() time.Time { return now.Add(30 * time.Minute) }
	if _, err := s2.Check(token, "laptop", ScopeBrowser); err != nil {
		t.Fatal(err)
	}
	s2.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, err := s2.Check(token, "laptop", ScopeBrowser); !errors.Is(err, ErrNoGrant) {
		t.Fatalf("expired grant accepted: %v", err)
	}
}

func TestLimitAndRevoke(t *testing.T) {
	s := Open(t.TempDir())
	token, _, _ := s.Issue("laptop", "", []string{ScopeBrowser, ScopePorts}, time.Hour)
	s.Limit([]string{ScopePorts})
	if _, err := s.Check(token, "laptop", ScopeBrowser); !errors.Is(err, ErrScope) {
		t.Fatalf("turned-off scope still allowed: %v", err)
	}
	if _, err := s.Check(token, "laptop", ScopePorts); err != nil {
		t.Fatal(err)
	}
	s.Revoke("laptop")
	if _, err := s.Check(token, "laptop", ""); !errors.Is(err, ErrNoGrant) {
		t.Fatalf("revoked grant accepted: %v", err)
	}
}

func TestOldGrantsBeyondTheCapGo(t *testing.T) {
	s := Open(t.TempDir())
	issue := func(chat string) string {
		tok, _, err := s.Issue("laptop", chat, []string{ScopeBrowser}, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	busy := issue("busy")
	// Many messages to other chats do not end a busy chat's grant.
	for i := range 20 {
		issue(fmt.Sprintf("other-%d", i))
	}
	if _, err := s.Check(busy, "laptop", ""); err != nil {
		t.Fatalf("another chat's messages evicted this one's grant: %v", err)
	}
	// A chat keeps its latest two tokens.
	a, b, c := issue("busy"), issue("busy"), issue("busy")
	if _, err := s.Check(a, "laptop", ""); err == nil {
		t.Fatal("the chat's third-newest token should be gone")
	}
	for _, tok := range []string{b, c} {
		if _, err := s.Check(tok, "laptop", ""); err != nil {
			t.Fatal(err)
		}
	}
	for range keepPerPeer + 5 {
		issue(fmt.Sprintf("x-%d", len(s.List())))
	}
	if n := len(s.List()); n != keepPerPeer {
		t.Fatalf("kept %d", n)
	}
	var news []string
	for range keepNewChat + 2 {
		news = append(news, issue(""))
	}
	if _, err := s.Check(news[0], "laptop", ""); err == nil {
		t.Fatal("new-chat tokens beyond the cap should go")
	}
}

func containsString(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
