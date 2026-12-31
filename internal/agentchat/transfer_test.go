// Tests of the agents export and import: a round trip between devices, what stays out, what is never replaced, and an old Covey folder.
package agentchat

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"covey/internal/hubstore"
)

const transferPass = "correct horse battery"

func codexLogin(refresh string) string {
	return `{"tokens":{"access_token":"access-` + refresh + `","refresh_token":"` + refresh + `"}}`
}

// putSeat signs a Codex seat in on m.
func putSeat(t *testing.T, m *Manager, name, account, id, refresh string) {
	t.Helper()
	writeFile(t, filepath.Join(m.signinDir("codex", name), "auth.json"), codexLogin(refresh))
	if err := m.setSeat("codex", name, seatMeta{Account: account, ID: id}); err != nil {
		t.Fatal(err)
	}
}

func transferCall(m *Manager, peer, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, Prefix+path, bytes.NewReader(b))
	if peer != "" {
		r.Header.Set(PeerHeader, peer)
	}
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, r)
	return w
}

func TestAgentsExportImportRoundTrip(t *testing.T) {
	from, _ := newTestManager(t)
	putSeat(t, from, "work", "work", "aaaaaaaaaaaaaaaa", "r1")
	putSeat(t, from, "work-2", "work", "bbbbbbbbbbbbbbbb", "r2")
	if _, _, err := from.SetAccountGroup("codex", "work", "Paid"); err != nil {
		t.Fatal(err)
	}
	if _, err := from.SaveProfileGroups([]string{"Paid", "Empty group"}); err != nil {
		t.Fatal(err)
	}
	const pin = "485729"
	if _, err := from.Secrets().Setup(pin); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"api-key": "secret-one", "shared": "from the file"} {
		if _, err := from.Secrets().Put(hubstore.Entry{Name: name, Note: "about " + name}, []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	from.Secrets().Lock()

	folder := t.TempDir()
	if w := transferCall(from, "", "/agents/export", AgentsExportRequest{Folder: folder, Passphrase: transferPass, PIN: "000000"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("export with a wrong PIN: %d %s", w.Code, w.Body)
	}
	if w := transferCall(from, "phone", "/agents/export", AgentsExportRequest{Folder: folder, Passphrase: transferPass, PIN: pin}); w.Code != http.StatusForbidden {
		t.Fatalf("export for a paired device: %d %s", w.Code, w.Body)
	}
	if _, err := from.ExportAgents(AgentsExportRequest{Folder: folder, Passphrase: "short", PIN: pin}); err == nil {
		t.Fatal("exported under a short passphrase")
	}
	if left, _ := os.ReadDir(folder); len(left) != 0 {
		t.Fatalf("a refused export left files: %v", left)
	}
	out, err := from.ExportAgents(AgentsExportRequest{Folder: folder, Passphrase: transferPass, PIN: pin, Secrets: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Seats) != 2 || out.Credentials != 2 {
		t.Fatalf("export: %+v", out)
	}
	if _, _, err := from.Secrets().Value("api-key"); err == nil {
		t.Fatal("the export left the credentials unlocked")
	}
	info, _ := os.Stat(out.Path)
	raw, _ := os.ReadFile(out.Path)
	if info.Mode().Perm() != 0o600 || bytes.Contains(raw, []byte("access-r1")) || bytes.Contains(raw, []byte("secret-one")) {
		t.Fatal("the export is readable without the passphrase")
	}

	to, _ := newTestManager(t)
	writeFile(t, filepath.Join(to.signinDir("codex", "work"), "auth.json"), codexLogin("other")) // the name is taken here
	if w := transferCall(to, "phone", "/agents/import", AgentsImportRequest{Path: out.Path, Passphrase: transferPass}); w.Code != http.StatusForbidden {
		t.Fatalf("import from a paired device: %d %s", w.Code, w.Body)
	}
	if w := transferCall(to, "", "/agents/import", AgentsImportRequest{Path: out.Path, Passphrase: "wrong horse"}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "wrong passphrase") {
		t.Fatalf("import with a wrong passphrase: %d %s", w.Code, w.Body)
	}
	in, err := to.ImportAgents(AgentsImportRequest{Path: out.Path, Passphrase: transferPass})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Seats) != 2 || !in.NeedsStore || in.Credentials != 0 {
		t.Fatalf("import without a credential store: %+v", in)
	}
	got := map[string]string{}
	for name, meta := range to.seatMetas() {
		got[meta.ID] = strings.TrimPrefix(name, "codex/")
		if meta.Account != "work" {
			t.Fatalf("%s is a seat of %q", name, meta.Account)
		}
	}
	for id, refresh := range map[string]string{"aaaaaaaaaaaaaaaa": "r1", "bbbbbbbbbbbbbbbb": "r2"} {
		if got[id] == "" || !strings.Contains(readFile(t, filepath.Join(to.signinDir("codex", got[id]), "auth.json")), `"`+refresh+`"`) {
			t.Fatalf("seat %s is not here with its sign-in: %v", id, got)
		}
	}
	if !strings.Contains(readFile(t, filepath.Join(to.signinDir("codex", "work"), "auth.json")), `"other"`) {
		t.Fatal("the import replaced a sign-in that was here")
	}
	if g := to.Settings().Accounts[accountKey("codex", got["aaaaaaaaaaaaaaaa"])].Group; g != "Paid" {
		t.Fatalf("group %q", g)
	}
	if g := to.ProfileGroups(); !slices.Contains(g, "Paid") || !slices.Contains(g, "Empty group") {
		t.Fatalf("groups %v", g)
	}

	// Again, now with a credential store: seats are here already, credentials are added, one is kept.
	if _, err := to.Secrets().Setup(pin); err != nil {
		t.Fatal(err)
	}
	if _, err := to.Secrets().Put(hubstore.Entry{Name: "shared"}, []byte("mine")); err != nil {
		t.Fatal(err)
	}
	in, err = to.ImportAgents(AgentsImportRequest{Path: out.Path, Passphrase: transferPass})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Seats) != 0 || len(in.Skipped) != 2 || in.Credentials != 1 || in.Kept != 1 || in.NeedsStore {
		t.Fatalf("second import: %+v", in)
	}
	if err := to.Secrets().Unlock(pin, "test", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"api-key": "secret-one", "shared": "mine"} {
		if e, v, err := to.Secrets().Value(name); err != nil || string(v) != want || (name == "api-key" && e.Note != "about api-key") {
			t.Fatalf("%s: %q %+v %v", name, v, e, err)
		}
	}
}

func TestAgentsImportFromAnOldFolder(t *testing.T) {
	saved := t.TempDir()
	old := &Manager{State: filepath.Join(saved, "laptop", "state")}
	putSeat(t, old, "mine", "mine", "cccccccccccccccc", "r3")
	putSeat(t, old, "empty", "empty", "dddddddddddddddd", "r4")
	writeFile(t, filepath.Join(old.signinDir("codex", "empty"), "auth.json"), `{}`)
	b := heldBorrow{Borrow: Borrow{Provider: "codex", Name: "hrm", Peer: "hub", Local: "borrower-1234567812345678"},
		ID: "eeeeeeeeeeeeeeee", Credential: "auth.json", Ready: true, Assigned: true}
	writeFile(t, filepath.Join(old.heldBorrowDir(b), "auth.json"), codexLogin("r5"))
	if err := storeBorrowRecord(filepath.Join(old.heldBorrowDir(b), "borrow.json"), b); err != nil {
		t.Fatal(err)
	}
	if err := old.setSeat("codex", b.Local, seatMeta{Account: "hrm", ID: "ffffffffffffffff", Home: "hub"}); err != nil {
		t.Fatal(err)
	}
	if err := old.SaveSettings(Settings{ProfileGroups: []string{"Paid"},
		Accounts: map[string]AccountPrefs{"codex/" + b.Local: {Group: "Paid"}}}); err != nil {
		t.Fatal(err)
	}

	m, _ := newTestManager(t)
	res, err := m.ImportAgents(AgentsImportRequest{Path: saved})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(res.Seats)
	if !slices.Equal(res.Seats, []string{"codex/hrm", "codex/mine"}) || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], "signed out") {
		t.Fatalf("import: %+v", res)
	}
	if meta := m.seatMetas()["codex/hrm"]; meta.ID != "ffffffffffffffff" || meta.Home != "" {
		t.Fatalf("hrm: %+v", meta)
	}
	if !m.isCoveySignin("codex", "hrm") || m.Settings().Accounts["codex/hrm"].Group != "Paid" {
		t.Fatal("the borrowed seat is not this device's own sign-in in its group")
	}
	if _, err := m.ImportAgents(AgentsImportRequest{Path: t.TempDir()}); err == nil {
		t.Fatal("imported a folder without Covey data")
	}
}
