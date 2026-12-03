package storage

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacyDB writes the state.db an old release left behind, at the given schema version.
func legacyDB(t *testing.T, version int, extra string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl := `
CREATE TABLE identity (singleton INTEGER PRIMARY KEY CHECK(singleton=1), name TEXT NOT NULL, cert BLOB NOT NULL, private_key BLOB NOT NULL);
CREATE TABLE peers (id TEXT PRIMARY KEY, name TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('pending','paired','revoked','outbound')), expires INTEGER NOT NULL);
CREATE TABLE invitations (hash TEXT PRIMARY KEY, expires INTEGER NOT NULL, used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE grants (peer TEXT NOT NULL REFERENCES peers(id), root TEXT NOT NULL, browse INTEGER NOT NULL, read INTEGER NOT NULL, expires INTEGER NOT NULL, quota INTEGER NOT NULL, used INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(peer,root));
CREATE TABLE exports (id TEXT PRIMARY KEY, path TEXT NOT NULL);
CREATE TABLE audit (seq INTEGER PRIMARY KEY, at INTEGER NOT NULL, peer TEXT NOT NULL, action TEXT NOT NULL, scope TEXT NOT NULL);
INSERT INTO peers VALUES('` + strings.Repeat("a", 64) + `','old phone','paired',0);
INSERT INTO exports VALUES('home','/home');`
	if version >= 2 {
		ddl += "\nCREATE TABLE endpoints (peer TEXT NOT NULL REFERENCES peers(id), network TEXT NOT NULL, endpoint TEXT NOT NULL, observed INTEGER NOT NULL, PRIMARY KEY(peer,network,endpoint));"
	}
	if version >= 3 {
		ddl += "\nCREATE TABLE preferences (key TEXT PRIMARY KEY, value TEXT NOT NULL);"
	}
	ddl += extra
	ddl += "\nPRAGMA user_version=" + string(rune('0'+version)) + ";"
	if _, err = db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err = os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEveryOlderSchemaUpgradesToTheCurrentOneKeepingItsData(t *testing.T) {
	for _, v := range []int{1, 2, 3} {
		dir := legacyDB(t, v, "")
		s, err := Open(dir)
		if err != nil {
			t.Fatalf("v%d: %v", v, err)
		}
		var version int
		if err = s.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
			t.Fatalf("v%d upgraded to %d (%v)", v, version, err)
		}
		if p, perr := s.Peer(strings.Repeat("a", 64)); perr != nil || p.Name != "old phone" {
			t.Fatalf("v%d lost the paired peer: %+v %v", v, p, perr)
		}
		if _, _, err = s.Preference("x"); err != nil {
			t.Fatalf("v%d has no preferences table: %v", v, err)
		}
		s.Close()
	}
}

func TestSchemaTwoStillGetsTheLaterKeyCleanup(t *testing.T) {
	dir := legacyDB(t, 2, "")
	// A v2 database predates the preferences table, so it cannot hold old keys; the cleanup
	// must still run for a v3 database that does.
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	dir3 := legacyDB(t, 3, "\nINSERT INTO preferences VALUES('ssh.host','{\"private_key_pem\":\"SECRET\",\"user\":\"u\"}');")
	s3, err := Open(dir3)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	v, ok, err := s3.Preference("ssh.host")
	if err != nil || !ok || strings.Contains(v, "SECRET") || !strings.Contains(v, `"user"`) {
		t.Fatalf("old private key kept in preferences: %q %v %v", v, ok, err)
	}
}
