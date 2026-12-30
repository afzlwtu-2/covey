// Check offline authenticity, incompatible targets, tampering, rollback and removal using disposable keys.
package addonpack

import (
	"covey/protocol"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x64 executable fixture")
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{t.TempDir(), hex.EncodeToString(pub)}
	raw, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Sign("android-aarch64-syncthing", "1", "", raw, priv); err == nil {
		t.Fatal("wrong architecture")
	}
	if _, err := Sign("../bad", "1", "", raw, priv); err == nil {
		t.Fatal("untrusted path")
	}
	const id = "linux-x86_64-core"
	file := filepath.Join(t.TempDir(), "test.pack")
	for _, ver := range []string{"1", "2"} {
		data, err := Sign(id, ver, "", append(raw, ver...), priv)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = Verify(data, hex.EncodeToString(make([]byte, 32))); err == nil {
			t.Fatal("wrong publisher")
		}
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = store.Change("install", file); err != nil {
			t.Fatal(err)
		}
		data[40] ^= 1
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = store.Change("install", file); err == nil {
			t.Fatal("accepted tampered package")
		}
		if _, err = store.Resolve(id); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := store.Change("rollback", id)
	if err != nil || entries[id].Version != "1" {
		t.Fatal(entries, err)
	}
	if err = os.WriteFile(entries[id].Path, []byte("broken"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Resolve(id); err == nil {
		t.Fatal("accepted corrupted file")
	}
	if _, err = store.Change("remove", id); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Resolve(id); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func testKeys(t *testing.T) (Store, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return Store{t.TempDir(), hex.EncodeToString(pub)}, priv
}

func packFile(t *testing.T, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "x"+Extension)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestUnusablePackageKeepsTheWorkingOne(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x64 executable fixture")
	}
	store, priv := testKeys(t)
	id := Local("syncthing")
	install := func(version, minCore, program string) error {
		raw, err := os.ReadFile(program)
		if err != nil {
			t.Fatal(err)
		}
		data, err := Sign(id, version, minCore, append(raw, version...), priv)
		if err != nil {
			t.Fatal(err)
		}
		_, err = store.Change("install", packFile(t, data))
		return err
	}
	if err := install("1", "", "/bin/true"); err != nil {
		t.Fatal(err)
	}
	good, err := store.Resolve(id)
	if err != nil {
		t.Fatal(err)
	}
	if install("2", "", "/bin/false") == nil {
		t.Fatal("activated a package that does not run")
	}
	old := protocol.AppVersion
	protocol.AppVersion = "0.3.9"
	defer func() { protocol.AppVersion = old }()
	if install("3", "0.3.10", "/bin/true") == nil {
		t.Fatal("activated a package for a newer Covey")
	}
	if now, err := store.Resolve(id); err != nil || now != good {
		t.Fatal(now, err)
	}
	files, err := os.ReadDir(store.dir())
	if err != nil || len(files) != 3 { // active.json, the executable and its signed file
		t.Fatal("left unused files", files, err)
	}
	// A damaged file is repaired by installing the same package again.
	if err = os.WriteFile(good, []byte("x"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = install("1", "", "/bin/true"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Resolve(id); err != nil {
		t.Fatal(err)
	}
}

func TestExportInstallsElsewhereWithTheSameSignature(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x64 executable fixture")
	}
	store, priv := testKeys(t)
	raw, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	data, err := Sign("linux-x86_64-core", "1", "", raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Change("install", packFile(t, data)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path, err := store.Export("linux-x86_64-core", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Export("linux-x86_64-core", dir); err == nil {
		t.Fatal("overwrote an existing file")
	}
	other := Store{t.TempDir(), store.Publisher}
	if _, err = other.Change("install", path); err != nil {
		t.Fatal(err)
	}
	stranger, _ := testKeys(t)
	if _, err = stranger.Change("install", path); err == nil {
		t.Fatal("accepted another publisher's package")
	}
}

func TestPackagesWorkUnderAnotherNameOfTheStateFolder(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x64 executable fixture")
	}
	store, priv := testKeys(t)
	raw, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	id := Local(KindWireGuard)
	data, err := Sign(id, "1", "", raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Change("install", packFile(t, data)); err != nil {
		t.Fatal(err)
	}
	// Android reaches the app's folder as /data/data/… and /data/user/0/….
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(store.State, alias); err != nil {
		t.Fatal(err)
	}
	path, err := Store{alias, store.Publisher}.Resolve(id)
	if err != nil || filepath.Dir(filepath.Dir(path)) != alias {
		t.Fatalf("%q, %v", path, err)
	}
}
