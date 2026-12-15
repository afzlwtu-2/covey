// Tests for Antigravity sign-ins held by Covey, with a fake agy that stores its token through
// the account's private keyring.
package agentchat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAgyLoginIntoPrivateKeyring(t *testing.T) {
	for _, tool := range []string{"dbus-daemon", "secret-tool"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	bin := t.TempDir()
	fake := `#!/bin/sh
[ "$1" = login ] && [ "$2" = --no-browser ] || { echo 'Error: unexpected argument "login".'; exit 2; }
[ -z "$DISPLAY$WAYLAND_DISPLAY" ] || { echo "display leaked"; exit 3; }
echo "Open this URL in a browser to sign in with Google:"
echo "  https://accounts.google.com/o/oauth2/auth?client_id=x&state=y"
echo "Paste the authorization code (or full callback URL) and press Enter:"
read code
[ "$code" = good-code ] || { echo "Error: login failed: invalid authorization code"; exit 1; }
printf '{"token":{"refresh_token":"r"},"id_token_email":"a@example.com"}' |
  secret-tool store --label="Password for 'antigravity' on 'gemini'" service gemini username antigravity || exit 4
echo "Signed in as a@example.com"
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"dbus-daemon", "secret-tool"} {
		p, _ := exec.LookPath(tool)
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	m := NewManager(t.TempDir(), &Launcher{Env: func() []string {
		return []string{"PATH=" + bin, "HOME=" + home, "DISPLAY=:9", "WAYLAND_DISPLAY=wayland-9"}
	}})
	var activityCalls atomic.Int32
	m.OnActivity = func() { activityCalls.Add(1) }
	defer m.stopKeyrings()
	ctx := context.Background()

	// A wrong code: agy fails, nothing is stored.
	l, err := m.StartAgyLogin(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(l.URL, "https://accounts.google.com/o/oauth2/auth?") {
		t.Fatalf("url: %q", l.URL)
	}
	if _, err := m.FinishAgyLogin(ctx, l.ID, "bad-code"); err == nil || !strings.Contains(err.Error(), "invalid authorization code") {
		t.Fatalf("bad code: %v", err)
	}
	if m.isCoveyAgy("work") {
		t.Fatal("a failed sign-in was kept")
	}

	activityCalls.Store(0)
	if m.HasWorking() {
		t.Fatal("HasWorking before login should be false")
	}

	l, err = m.StartAgyLogin(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if !m.HasWorking() {
		t.Fatal("HasWorking should be true while an interactive sign-in is active")
	}
	if activityCalls.Load() == 0 {
		t.Fatal("OnActivity should fire when interactive sign-in starts")
	}
	a, err := m.FinishAgyLogin(ctx, l.ID, "good-code")
	if err != nil {
		t.Fatal(err)
	}
	if m.HasWorking() {
		t.Fatal("HasWorking should return false once interactive sign-in finishes")
	}
	if !a.Covey || a.Account != "work" || a.Provider != "agy" {
		t.Fatalf("account: %+v", a)
	}
	if got := m.coveyAgyAccounts(); len(got) != 1 || got[0] != "work" {
		t.Fatalf("covey accounts: %v", got)
	}
	// A chat on it runs with its own keyring, with the stored sign-in in it.
	env, hold, err := m.agyAccountEnv(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(bin, "secret-tool"), "lookup", "service", "gemini", "username", "antigravity")
	cmd.Env = []string{"DBUS_SESSION_BUS_ADDRESS=" + env["DBUS_SESSION_BUS_ADDRESS"]}
	out, err := cmd.Output()
	hold()
	if err != nil || !strings.Contains(string(out), "a@example.com") {
		t.Fatalf("lookup: %v %q", err, out)
	}

	// An agy without the login command is explained.
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho 'Error: unexpected argument \"login\".'\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartAgyLogin(ctx, "other"); err == nil || !strings.Contains(err.Error(), "agy update") {
		t.Fatalf("old agy: %v", err)
	}
	if _, err := m.StartAgyLogin(ctx, "bad name!"); err == nil {
		t.Fatal("bad name accepted")
	}

	if err := m.RemoveAgyAccount("work"); err != nil {
		t.Fatal(err)
	}
	if len(m.coveyAgyAccounts()) != 0 {
		t.Fatal("account not removed")
	}
}
