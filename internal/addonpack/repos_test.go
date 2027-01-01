// Checks adding, pinning, mixing and removing repositories, and what one may not offer or take over.
package addonpack

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (s *shop) plugin(t *testing.T, name, version string, p Plugin, raw []byte, key ed25519.PrivateKey) Offer {
	t.Helper()
	id := Local(name)
	data, err := SignPlugin(id, version, "", p, raw, key)
	if err != nil {
		t.Fatal(err)
	}
	public := hex.EncodeToString(key.Public().(ed25519.PublicKey))
	m, _, err := Verify(data, public)
	if err != nil {
		t.Fatal(err)
	}
	s.files[id+Extension] = data
	return Offer{Manifest: m, Packed: int64(len(data)), Repo: s.URL, Key: public}
}

func TestAddress(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for _, good := range []string{"https://example.com/x/", "http://localhost:8740", "http://192.168.1.4:80/r", "http://100.100.1.1", "http://nas.local/covey",
		"http://example.com/r#" + key, "https://example.com#" + strings.ToUpper(key)} {
		if u, k, err := parseAddress(good); err != nil || strings.HasSuffix(u, "/") || strings.Contains(u, "#") || strings.Contains(good, "#") != (k == key) {
			t.Fatal(good, u, k, err)
		}
	}
	for _, bad := range []string{"localhost:8080", "ftp://x/y", "file:///etc", "http://user:pass@x", "https://x?a=b", "https://", "http://example.com/r", "https://x#abc", "http://8.8.8.8"} {
		if _, _, err := parseAddress(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestSeveralRepositories(t *testing.T) {
	raw := linuxOnly(t)
	store, covey := testKeys(t)
	_, other := testKeys(t)
	ctx := context.Background()
	page := Plugin{Name: "Notes", About: "Shared notes", Page: true}
	theirs := newShop(t)
	notes := theirs.plugin(t, "notes", "1.0", page, raw, other)
	fake := theirs.offer(t, Local("files"), "9.9", raw, other) // pretends to be Covey's
	theirs.list(t, other, notes, fake)

	// Looking changes nothing; adding pins the key.
	l, err := store.Look(ctx, theirs.URL, "")
	if err != nil || l.Name != "Shop" || len(l.Packages) != 1 || l.Packages[0] != notes {
		t.Fatal(l, err)
	}
	if repos, _ := store.Repos(); len(repos) != 1 || !repos[0].Builtin {
		t.Fatal(repos)
	}
	if _, err = store.AddRepo(ctx, theirs.URL, hex.EncodeToString(covey.Public().(ed25519.PublicKey))); err == nil {
		t.Fatal("accepted another key than the owner gave")
	}
	if _, err = store.AddRepo(ctx, theirs.URL+"/", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AddRepo(ctx, theirs.URL, ""); err == nil {
		t.Fatal("added twice")
	}
	if err = store.SetRepo(DefaultURL(), "remove"); err == nil {
		t.Fatal("removed Covey's own repository")
	}
	if err = store.SetRepo(DefaultURL(), "off"); err != nil {
		t.Fatal(err)
	}
	// Covey's packages from a copy of its repository, a plugin from the other one.
	mirror := newShop(t)
	files := mirror.offer(t, Local("files"), "1.0", raw, covey)
	mirror.list(t, covey, files)
	if _, err = store.AddRepo(ctx, mirror.URL, ""); err != nil {
		t.Fatal(err)
	}
	offers, err := store.Offers(ctx)
	if err != nil || len(offers.All) != 2 {
		t.Fatal(offers, err)
	}
	if o, ok := offers.Find(files.ID, store.Publisher); !ok || o != files {
		t.Fatal(o)
	}
	for _, o := range offers.All {
		if err = store.Download(ctx, o, nil); err != nil {
			t.Fatal(o.ID, err)
		}
	}
	// A file of that repository cannot replace a part of Covey either, nor may another
	// repository take over an installed plugin.
	file := filepath.Join(t.TempDir(), "x")
	if err = os.WriteFile(file, theirs.files[fake.ID+Extension], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Change("install", file); err == nil || !strings.Contains(err.Error(), "only Covey's publisher") {
		t.Fatal(err)
	}
	mirror.plugin(t, "notes", "2.0", page, raw, covey)
	if err = os.WriteFile(file, mirror.files[notes.ID+Extension], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Change("install", file); err == nil || !strings.Contains(err.Error(), "another repository") {
		t.Fatal(err)
	}
	// One that is down keeps its last list and does not stop the others.
	delete(theirs.files, CatalogName)
	listings, err := store.Listings(ctx, true)
	if err != nil || listings[1].Error == "" || len(listings[1].Packages) != 1 || listings[1].Seen == 0 || listings[2].Error != "" {
		t.Fatal(listings, err)
	}
	if offers, err = store.Offers(ctx); err != nil || len(offers.All) != 1 || len(offers.Problems) != 1 {
		t.Fatal(offers, err)
	}
	// One that is signed by somebody else now is refused.
	_, thief := testKeys(t)
	theirs.list(t, thief)
	if listings, _ = store.Listings(ctx, true); !strings.Contains(listings[1].Error, "another key") {
		t.Fatal(listings[1])
	}
	// Without the repository the plugin stays and its files can still be checked.
	if err = store.SetRepo(theirs.URL, "remove"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Resolve(notes.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, theirs.files[notes.ID+Extension], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Change("remove", notes.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Change("install", file); err == nil || !strings.Contains(err.Error(), "not signed by") {
		t.Fatal("installed without its repository", err)
	}
}

func TestPluginDescription(t *testing.T) {
	raw := linuxOnly(t)
	_, key := testKeys(t)
	good := Plugin{Name: "Notes", About: "Shared notes", Command: true}
	if _, err := SignPlugin(Local("notes"), "1", "", good, raw, key); err != nil {
		t.Fatal(err)
	}
	for why, p := range map[string]Plugin{
		"nothing":     {},
		"no name":     {Command: true},
		"no use":      {Name: "Notes"},
		"control":     {Name: "No\x1b[2Jtes", Command: true},
		"direction":   {Name: "No\u202etes", Command: true},
		"long":        {Name: strings.Repeat("n", 41), Command: true},
		"bad website": {Name: "Notes", Command: true, Website: "javascript:alert(1)"},
	} {
		if _, err := SignPlugin(Local("notes"), "1", "", p, raw, key); err == nil {
			t.Fatal("accepted", why)
		}
	}
	for _, id := range []string{"Notes", "n", "files", "tailnet", "a/b", "../x", "1a"} {
		if _, err := SignPlugin(Local(id), "1", "", good, raw, key); err == nil {
			t.Fatal("accepted the name", id)
		}
	}
	if _, err := SignPlugin(Local("files"), "1", "", Plugin{}, raw, key); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubAddress(t *testing.T) {
	const project = "https://github.com/someone/their-covey"
	for address, want := range map[string]string{
		project:                            project + latest,
		project + "/":                      project + latest,
		project + ".git":                   project + latest,
		project + "/releases":              project + latest,
		project + "/releases/latest":       project + latest,
		project + "/releases/tag/v1.2":     project + "/releases/download/v1.2",
		project + "/releases/download/v1":  project + "/releases/download/v1",
		"https://example.com/someone/repo": "https://example.com/someone/repo",
	} {
		if got, _, err := parseAddress(address); err != nil || got != want {
			t.Errorf("%s: %s, want %s (%v)", address, got, want, err)
		}
	}
}

func TestUnpublishedVersionUsesTheNewestRelease(t *testing.T) {
	store, covey := testKeys(t)
	shop := newShop(t)
	was := ownRepo
	ownRepo = shop.URL
	t.Cleanup(func() { ownRepo = was })
	ctx := context.Background()
	refresh := func() Listing {
		t.Helper()
		l, err := store.Listings(ctx, true)
		if err != nil || len(l) != 1 {
			t.Fatal(l, err)
		}
		return l[0]
	}
	// Nothing published at all: that is said, and is no empty list.
	if l := refresh(); !strings.Contains(l.Error, "no Covey package list at") || l.Seen != 0 {
		t.Fatal(l)
	}
	files := shop.offer(t, Local("files"), "1.0", linuxOnly(t), covey)
	shop.list(t, covey, files)
	moved := map[string][]byte{}
	for name, data := range shop.files {
		moved["releases/latest/download/"+name] = data
	}
	shop.files = moved
	l := refresh()
	if l.Error != "" || len(l.Packages) != 1 || l.Packages[0].Repo != DefaultURL() {
		t.Fatal(l)
	}
	if err := store.Download(ctx, l.Packages[0], nil); err != nil {
		t.Fatal(err)
	}
	// The same repository by its page is already there.
	if _, err := store.AddRepo(ctx, ownRepo+latest, store.Publisher); err == nil || !strings.Contains(err.Error(), "already on the list") {
		t.Fatal(err)
	}
}

func TestRepositoryProblemsAreTold(t *testing.T) {
	status := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	r := Repo{URL: server.URL}
	for code, want := range map[int]string{404: "no Covey package list at", 429: "try again later", 403: "try again later", 503: "a problem of its own", 410: "410"} {
		status = code
		if _, err := r.fetch(context.Background()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v", code, err)
		}
	}
	server.Close()
	if _, err := r.fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "could not reach") {
		t.Error(err)
	}
}
