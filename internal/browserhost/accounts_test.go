// Tests finding and copying a signed-in browser profile (a fake one), and, with COVEY_TEST_ACCOUNTS=1, that the owner's real profile copy keeps its sign-ins in headless Chromium (counts only, never values).
package browserhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"covey/internal/cdp"
)

func TestCopyProfileLeavesCaches(t *testing.T) {
	src := t.TempDir()
	_ = os.WriteFile(filepath.Join(src, "Local State"), []byte(`{"profile":{"last_used":"Profile 1"}}`), 0o600)
	for _, f := range []string{"Profile 1/Cookies", "Profile 1/Local Storage/leveldb/000003.log", "Profile 1/Cache/data_0", "Profile 1/Service Worker/CacheStorage/x", "Profile 1/SingletonLock"} {
		p := filepath.Join(src, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte("x"), 0o600)
	}
	dst := filepath.Join(t.TempDir(), "profile")
	if err := copyProfile(AccountsSource{Data: src, Profile: "Profile 1"}, dst); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]bool{"Local State": true, "Profile 1/Cookies": true, "Profile 1/Local Storage/leveldb/000003.log": true,
		"Profile 1/Cache": false, "Profile 1/Service Worker/CacheStorage": false, "Profile 1/SingletonLock": false} {
		_, err := os.Stat(filepath.Join(dst, f))
		if (err == nil) != want {
			t.Fatalf("%s copied=%v want %v", f, err == nil, want)
		}
	}
	if st, _ := os.Stat(filepath.Join(dst, "Profile 1", "Cookies")); st.Mode().Perm() != 0o600 {
		t.Fatalf("copy mode %v", st.Mode())
	}
}

func TestFindAccountsDetectsBraveOrigin(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "brave-origin")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(home, ".config", "BraveSoftware", "Brave-Origin")
	if err := os.MkdirAll(filepath.Join(data, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "Local State"), []byte(`{"profile":{"last_used":"Default","info_cache":{"Default":{"name":"Owner"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", binDir)
	got, err := FindAccounts("brave-origin", "")
	if err != nil {
		t.Fatalf("FindAccounts brave-origin: %v", err)
	}
	if got.Browser != "brave-origin" || got.Profile != "Default" || got.Bin != fakeBin {
		t.Fatalf("unexpected source: %+v", got)
	}
	// Asking for "brave" falls back cleanly to brave-origin when standard Brave is absent.
	alias, err := FindAccounts("brave", "")
	if err != nil || alias.Browser != "brave-origin" {
		t.Fatalf("FindAccounts brave alias: %+v, %v", alias, err)
	}
	if bin, err := Find(); err != nil || bin != fakeBin {
		t.Fatalf("Find = %q (%v), want %q", bin, err, fakeBin)
	}
}

func TestDesktopEnvFillsBus(t *testing.T) {
	env := desktopEnv([]string{"PATH=/usr/bin"})
	run := filepath.Join("/run/user", itoa(os.Getuid()))
	if _, err := os.Stat(filepath.Join(run, "bus")); err == nil && envOf(env, "DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Fatal("no session bus added")
	}
	if envOf(desktopEnv([]string{"DBUS_SESSION_BUS_ADDRESS=x"}), "DBUS_SESSION_BUS_ADDRESS") != "x" {
		t.Fatal("an existing bus was replaced")
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestRealAccountsProfileKeepsSignIns(t *testing.T) {
	if os.Getenv("COVEY_TEST_ACCOUNTS") != "1" {
		t.Skip("set COVEY_TEST_ACCOUNTS=1 to copy this user's real browser profile")
	}
	state := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	src, err := FindAccounts(os.Getenv("COVEY_TEST_BROWSER"), "")
	if err != nil {
		t.Skip(err)
	}
	addr, err := EndpointWith(ctx, state, Options{Accounts: true, Browser: src.Browser, Visible: os.Getenv("COVEY_TEST_VISIBLE") == "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(state)
	c, err := cdp.Connect(ctx, addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	raw, err := c.Call(ctx, "Network.getAllCookies", nil)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Cookies []struct {
			Domain, Value string
		} `json:"cookies"`
	}
	_ = json.Unmarshal(raw, &r)
	withValue := 0
	for _, ck := range r.Cookies {
		if ck.Value != "" {
			withValue++
		}
	}
	t.Logf("%s/%s: %d cookies, %d readable", src.Browser, src.Profile, len(r.Cookies), withValue)
	if len(r.Cookies) > 0 && withValue == 0 {
		t.Fatal("the copied cookies cannot be decrypted (keyring not reached)")
	}
}
