// Checks the signed package list, downloads from a server that misbehaves in every way, and folder packages with unsafe names.
package addonpack

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// shop serves signed packages the way a download server does.
type shop struct {
	*httptest.Server
	files map[string][]byte
}

func newShop(t *testing.T) *shop {
	s := &shop{files: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := s.files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *shop) offer(t *testing.T, id, version string, raw []byte, key ed25519.PrivateKey) Offer {
	t.Helper()
	data, err := Sign(id, version, "", raw, key)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := Verify(data, hex.EncodeToString(key.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	s.files[id+Extension] = data
	return Offer{Manifest: m, Packed: int64(len(data)), Repo: s.URL, Key: hex.EncodeToString(key.Public().(ed25519.PublicKey))}
}

func (s *shop) list(t *testing.T, key ed25519.PrivateKey, offers ...Offer) {
	t.Helper()
	data, err := SignCatalog("Shop", "", offers, key)
	if err != nil {
		t.Fatal(err)
	}
	s.files[CatalogName] = data
}

func linuxOnly(t *testing.T) []byte {
	t.Helper()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x64 executable fixture")
	}
	raw, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// use turns the shop into Covey's own repository on another address, so its lists can also fail.
func (s *shop) use(t *testing.T, store Store, key ed25519.PrivateKey) {
	t.Helper()
	err := store.changeRepos(func(f *repoFile) error {
		f.BuiltinOff = true
		f.Repos = append(f.Repos, Repo{URL: s.URL, Name: "Shop", Enabled: true, Key: hex.EncodeToString(key.Public().(ed25519.PublicKey))})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDownload(t *testing.T) {
	raw := linuxOnly(t)
	store, key := testKeys(t)
	s := newShop(t)
	s.use(t, store, key)
	ctx := context.Background()
	if _, err := store.Offers(ctx); err == nil || !strings.Contains(err.Error(), "no Covey package list") {
		t.Fatal(err)
	}
	id := Local("files")
	offer := s.offer(t, id, "1.2.3", raw, key)
	s.list(t, key, offer)
	catalog, err := store.Offers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := catalog.Find(id, store.Publisher)
	if !ok || got != offer || got.API != ProgramAPI {
		t.Fatal(got, offer)
	}
	last := int64(0)
	if err := store.Download(ctx, got, func(done, total int64) { last = done; _ = total }); err != nil {
		t.Fatal(err)
	}
	if last != offer.Packed {
		t.Fatal("progress ended at", last)
	}
	if _, err := store.Resolve(id); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(store.State, ".package-*")); len(left) > 0 {
		t.Fatal("temporary files stay", left)
	}

	// The same program under a newer version is an update too, once.
	if err := store.Download(ctx, s.offer(t, id, "1.2.4", raw, key), nil); err != nil {
		t.Fatal(err)
	}
	if entries, _ := store.List(); entries[id].Version != "1.2.4" {
		t.Fatal(entries[id].Version)
	}
	if _, err := store.Resolve(id); err != nil {
		t.Fatal(err)
	}

	// An older correctly signed package never replaces a newer one.
	old := s.offer(t, id, "1.2.2", append(raw, 'x'), key)
	if err := store.Download(ctx, old, nil); err == nil {
		t.Fatal("went back a version")
	}
	// The server sends something else than it lists.
	newer := s.offer(t, id, "1.2.5", append(raw, 'y'), key)
	s.offer(t, id, "1.2.5", append(raw, 'z', 'z'), key)
	if err := store.Download(ctx, newer, nil); err == nil {
		t.Fatal("accepted another package")
	}
	newer = s.offer(t, id, "1.2.5", append(raw, 'y'), key)
	s.files[id+Extension] = s.files[id+Extension][:newer.Packed-20]
	if err := store.Download(ctx, newer, nil); err == nil {
		t.Fatal("accepted a part")
	}
	if entries, _ := store.List(); entries[id].Version != "1.2.4" {
		t.Fatal(entries[id])
	}
}

func TestListMustBeSigned(t *testing.T) {
	raw := linuxOnly(t)
	store, key := testKeys(t)
	_, other := testKeys(t)
	s := newShop(t)
	s.use(t, store, key)
	offer := s.offer(t, Local("files"), "1", raw, key)
	s.list(t, other, offer)
	if _, err := store.Offers(context.Background()); err == nil {
		t.Fatal("accepted another publisher's list")
	}
	s.list(t, key, offer)
	s.files[CatalogName][20] ^= 1
	if _, err := store.Offers(context.Background()); err == nil {
		t.Fatal("accepted a changed list")
	}
}

func TestProgramsOfAnotherCoveyWait(t *testing.T) {
	raw := linuxOnly(t)
	store, key := testKeys(t)
	id := Local("files")
	data, err := Sign(id, "1", "", raw, key)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "p")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Change("install", file); err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(store.dir(), "active.json")
	saved, _ := os.ReadFile(list)
	if err := os.WriteFile(list, bytes.Replace(saved, []byte(`"api":1`), []byte(`"api":2`), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve(id); err != ErrOutdated {
		t.Fatal(err)
	}
}

func TestFolderPackage(t *testing.T) {
	raw := linuxOnly(t)
	store, key := testKeys(t)
	app := t.TempDir()
	if err := os.MkdirAll(filepath.Join(app, "data", "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"covey": 0755, "data/assets/a.txt": 0644} {
		if err := os.WriteFile(filepath.Join(app, name), raw, mode); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := PackTree(app)
	if err != nil {
		t.Fatal(err)
	}
	data, err := Sign("linux-x86_64-gui", "1", "", tree, key)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "p")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Change("install", file); err != nil {
		t.Fatal(err)
	}
	path, err := store.Resolve("linux-x86_64-gui")
	if err != nil || filepath.Base(path) != "covey" {
		t.Fatal(path, err)
	}
	asset := filepath.Join(filepath.Dir(path), "data", "assets", "a.txt")
	if st, err := os.Stat(asset); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	if err := os.Remove(asset); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve("linux-x86_64-gui"); err == nil {
		t.Fatal("accepted an incomplete app")
	}
	if _, err := store.Change("install", file); err != nil { // repairs it
		t.Fatal(err)
	}
	if _, err := store.Resolve("linux-x86_64-gui"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Change("remove", "linux-x86_64-gui"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("files stay", err)
	}
}

func TestFolderPackageRefusesUnsafeNames(t *testing.T) {
	raw := linuxOnly(t)
	_, key := testKeys(t)
	for name, entries := range map[string][]tar.Header{
		"escape":   {{Name: "../x", Typeflag: tar.TypeReg}},
		"absolute": {{Name: "/x", Typeflag: tar.TypeReg}},
		"dots":     {{Name: "a/../../x", Typeflag: tar.TypeReg}},
		"link":     {{Name: "x", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		"hardlink": {{Name: "x", Typeflag: tar.TypeLink, Linkname: "covey"}},
		"device":   {{Name: "x", Typeflag: tar.TypeChar}},
		"twice":    {{Name: "x", Typeflag: tar.TypeReg}, {Name: "x", Typeflag: tar.TypeReg}},
		"file dir": {{Name: "x", Typeflag: tar.TypeReg}, {Name: "x/y", Typeflag: tar.TypeReg}},
	} {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		_ = w.WriteHeader(&tar.Header{Name: "covey", Mode: 0755, Size: int64(len(raw)), Typeflag: tar.TypeReg})
		_, _ = w.Write(raw)
		for _, h := range entries {
			if err := w.WriteHeader(&h); err != nil {
				t.Fatal(name, err)
			}
		}
		_ = w.Close()
		if _, err := Sign("linux-x86_64-gui", "1", "", b.Bytes(), key); err == nil {
			t.Fatal("accepted", name)
		}
	}
}
