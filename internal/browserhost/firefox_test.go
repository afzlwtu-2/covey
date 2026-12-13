// Tests Firefox sign-ins in Covey's Chromium against a real headless Chromium and a fake Firefox profile: cookies load (host-only stays host-only), a refreshed token is written back with a backup, an open Firefox defers it, and a cookie both sides changed keeps Firefox's value.
package browserhost

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const mozSchema = `CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT NOT NULL DEFAULT '', name TEXT, value TEXT, host TEXT, path TEXT, expiry INTEGER, lastAccessed INTEGER, creationTime INTEGER, isSecure INTEGER, isHttpOnly INTEGER, inBrowserElement INTEGER DEFAULT 0, sameSite INTEGER DEFAULT 0, schemeMap INTEGER DEFAULT 0, isPartitionedAttributeSet INTEGER DEFAULT 0, updateTime INTEGER, CONSTRAINT moz_uniqueid UNIQUE (name, host, path, originAttributes))`

func fakeFirefox(t *testing.T, home string) (string, *sql.DB) {
	t.Helper()
	root := filepath.Join(home, ".config", "mozilla", "firefox")
	prof := filepath.Join(root, "abc.default-release")
	if err := os.MkdirAll(prof, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[Profile0]\nName=default-release\nIsRelative=1\nPath=abc.default-release\n\n[Install1]\nDefault=abc.default-release\n"), 0o600)
	db, err := sql.Open("sqlite3", filepath.Join(prof, "cookies.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exp := time.Now().Add(30 * 24 * time.Hour).UnixMilli()
	for _, q := range []string{mozSchema,
		`INSERT INTO moz_cookies (name,value,host,path,expiry,isSecure,isHttpOnly,sameSite) VALUES ('sid','old-token','.example.test','/',` + itoa64(exp) + `,1,1,1)`,
		`INSERT INTO moz_cookies (name,value,host,path,expiry,isSecure,isHttpOnly,sameSite) VALUES ('pref','a','app.example.test','/',` + itoa64(exp) + `,1,0,0)`,
		`INSERT INTO moz_cookies (name,value,host,path,expiry,isSecure,isHttpOnly,sameSite) VALUES ('gone','x','.example.test','/',1000,0,0,0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return prof, db
}

func itoa64(n int64) string { return itoa(int(n)) }

func TestFirefoxCookiesRoundTrip(t *testing.T) {
	if _, err := Find(); err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	open := false
	firefoxProcess = func() bool { return open }
	t.Cleanup(func() { firefoxProcess = func() bool { return false } })
	prof, db := fakeFirefox(t, home)
	src, err := FindAccounts("firefox", "")
	if err != nil || !src.Cookies || src.Data != prof {
		t.Fatalf("source %+v %v", src, err)
	}
	state := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	addr, err := EndpointWith(ctx, state, Options{Accounts: true, Browser: "firefox"})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(state)
	got, err := chromiumCookies(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Cookie{}
	for _, c := range got {
		byName[c.Name] = c
	}
	t.Logf("loaded %d cookies into Chromium at %s", len(got), addr)
	if byName["sid"].Value != "old-token" || byName["sid"].Domain != ".example.test" || !byName["sid"].HTTPOnly {
		t.Fatalf("sid: %+v", byName["sid"])
	}
	if byName["pref"].Domain != "app.example.test" {
		t.Fatalf("host-only cookie became %q", byName["pref"].Domain)
	}
	if _, ok := byName["gone"]; ok {
		t.Fatal("an expired cookie was loaded")
	}
	// The site refreshes the token in Covey's browser; Firefox is open, so it waits.
	refresh := func(name, domain, value string) {
		t.Helper()
		c := byName[name]
		c.Value = value
		if err := browserCall(ctx, addr, "Storage.setCookies", map[string]any{"cookies": []any{cdpCookie(c)}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	refresh("sid", ".example.test", "new-token")
	open = true
	res, err := SyncFirefox(ctx, state)
	if err != nil || res.Pending != 1 || res.Written != 0 {
		t.Fatalf("while open: %+v %v", res, err)
	}
	var v string
	_ = db.QueryRow(`SELECT value FROM moz_cookies WHERE name='sid'`).Scan(&v)
	if v != "old-token" {
		t.Fatal("written while Firefox was open")
	}
	// Firefox closes: the token goes back, with a backup of the old database.
	open = false
	res, err = SyncFirefox(ctx, state)
	if err != nil || res.Written != 1 {
		t.Fatalf("closed: %+v %v", res, err)
	}
	var exp int64
	_ = db.QueryRow(`SELECT value, expiry FROM moz_cookies WHERE name='sid'`).Scan(&v, &exp)
	if v != "new-token" || exp < time.Now().UnixMilli() {
		t.Fatalf("written back: %q %d (expiry must stay in ms)", v, exp)
	}
	if _, err := os.Stat(filepath.Join(state, "browser-firefox", "cookies.sqlite.bak")); err != nil {
		t.Fatal("no backup")
	}
	// Both sides change one cookie: the owner's Firefox wins, and the next start loads it.
	refresh("pref", "app.example.test", "from-covey")
	if _, err := db.Exec(`UPDATE moz_cookies SET value='from-firefox' WHERE name='pref'`); err != nil {
		t.Fatal(err)
	}
	if res, _ = SyncFirefox(ctx, state); res.Written != 0 {
		t.Fatalf("overwrote Firefox's own change: %+v", res)
	}
	if _, err := EndpointWith(ctx, state, Options{Accounts: true, Browser: "firefox"}); err != nil {
		t.Fatal(err)
	}
	got, _ = chromiumCookies(ctx, addr)
	for _, c := range got {
		if c.Name == "pref" && c.Value != "from-firefox" {
			t.Fatalf("pref is %q", c.Value)
		}
	}
	_ = db.QueryRow(`SELECT value FROM moz_cookies WHERE name='pref'`).Scan(&v)
	if v != "from-firefox" {
		t.Fatalf("Firefox's pref changed to %q", v)
	}
}
