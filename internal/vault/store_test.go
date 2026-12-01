package vault

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreOpensUnknownPasswordWithoutWriting(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "store")}
	id, keys, err := s.Open("123#$1")
	if err != nil || id != "" || keys != nil {
		t.Fatalf("unknown password: %q %v %v", id, keys, err)
	}
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Fatalf("opening must not touch the disk: %v", err)
	}
	if _, _, err := s.Open("abc"); err != ErrWeakPassword {
		t.Fatalf("short password: %v", err)
	}
}

func TestStoreMaterializeThenOpen(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "store")}
	id, keys, err := s.Materialize("1234@j")
	if err != nil || !IsPasswordID(id) {
		t.Fatalf("materialize: %q %v", id, err)
	}
	dir, _ := s.Path(id)
	v, err := Open(dir, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Mkdir("/photos"); err != nil {
		t.Fatal(err)
	}
	v.Close()
	keys.Wipe()

	again, keys2, err := s.Open("1234@j")
	if err != nil || again != id || keys2 == nil {
		t.Fatalf("reopen: %q %v", again, err)
	}
	v, err = Open(dir, keys2)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := v.List("/")
	v.Close()
	if err != nil || len(entries) != 1 || entries[0].Name != "photos" {
		t.Fatalf("entries: %+v %v", entries, err)
	}
	// A second password is a different, still unwritten vault.
	if other, k, err := s.Open("123#$1"); err != nil || other != "" || k != nil {
		t.Fatalf("other password: %q %v", other, err)
	}
	if same, _, err := s.Materialize("1234@j"); err != nil || same != id {
		t.Fatalf("materializing twice must reuse the vault: %q %v", same, err)
	}
	items, _ := os.ReadDir(s.Dir)
	vaults := 0
	for _, item := range items {
		if item.IsDir() {
			vaults++
		}
	}
	if vaults != 1 {
		t.Fatalf("one vault expected on disk, found %d", vaults)
	}
}

func TestStoreChangePassphraseAndDestroy(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "store")}
	id, keys, err := s.Materialize("first-pass")
	must(t, err)
	keys.Wipe()
	other, keys, err := s.Materialize("other-pass")
	must(t, err)
	keys.Wipe()
	if _, err := s.ChangePassphrase(id, "first-pass", "other-pass"); err != ErrPasswordUsed {
		t.Fatalf("taking another vault's password: %v", err)
	}
	next, err := s.ChangePassphrase(id, "first-pass", "second-pass")
	must(t, err)
	if old, k, _ := s.Open("first-pass"); old != "" || k != nil {
		t.Fatal("the old password must no longer open the vault")
	}
	found, keys, err := s.Open("second-pass")
	if err != nil || found != next {
		t.Fatalf("new password: %q %v", found, err)
	}
	if err := s.Destroy(other, keys); err == nil {
		t.Fatal("destroy must check the keys")
	}
	must(t, s.Destroy(next, keys))
	if found, _, _ := s.Open("second-pass"); found != "" {
		t.Fatal("destroyed vault still opens")
	}
	if !IsPasswordID(other) || IsPasswordID("p-../x") || IsPasswordID("abc") {
		t.Fatal("ID validation")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
