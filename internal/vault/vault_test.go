package vault

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pass = "correct horse battery"

func newVault(t *testing.T) (string, *Vault) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vault")
	if err := Create(dir, pass); err != nil {
		t.Fatal(err)
	}
	keys, err := Unlock(dir, pass)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Open(dir, keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	return dir, v
}

func names(t *testing.T, v *Vault, p string) []string {
	t.Helper()
	entries, err := v.List(p)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Kind[:1]+":"+e.Name)
	}
	return out
}

func TestVaultLayoutAndUnlock(t *testing.T) {
	dir, v := newVault(t)
	for _, name := range []string{ConfigName, MasterkeyName} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	root := v.keys.dirPath("")
	if len(root) != len("d/")+2+1+30 {
		t.Fatalf("root dir path %q", root)
	}
	if _, err := os.Stat(filepath.Join(dir, root, "dirid.c9r")); err != nil {
		t.Fatal("root dirid.c9r missing")
	}
	if _, err := Unlock(dir, "wrong passphrase"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if err := Create(filepath.Join(t.TempDir(), "x"), "short"); err == nil {
		t.Fatal("short passphrase accepted")
	}
	if err := Create(dir, pass); err == nil {
		t.Fatal("non-empty folder accepted")
	}
	other, _ := NewKeys(bytes.Repeat([]byte{7}, KeyLen))
	if _, err := Open(dir, other); err == nil {
		t.Fatal("foreign key accepted")
	}
}

func TestVaultFilesFoldersAndLongNames(t *testing.T) {
	dir, v := newVault(t)
	data := make([]byte, chunkPlain*2+123)
	rand.Read(data)
	if err := v.Mkdir("/Docs"); err != nil {
		t.Fatal(err)
	}
	if err := v.Mkdir("/Docs/Sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.WriteFile("/Docs/big.bin", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if _, err := v.WriteFile("/empty.txt", strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("ü", 120) + ".txt"
	if _, err := v.WriteFile("/Docs/"+long, strings.NewReader("long")); err != nil {
		t.Fatal(err)
	}
	longDir := strings.Repeat("d", 200)
	if err := v.Mkdir("/" + longDir); err != nil {
		t.Fatal(err)
	}
	if _, err := v.WriteFile("/"+longDir+"/inner.txt", strings.NewReader("inner")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(t, v, "/"), ","); got != "d:"+longDir+",d:Docs,f:empty.txt" {
		t.Fatalf("root: %s", got)
	}
	if got := strings.Join(names(t, v, "/Docs"), ","); got != "d:Sub,f:big.bin,f:"+long {
		t.Fatalf("docs: %s", got)
	}
	e, err := v.Stat("/Docs/big.bin")
	if err != nil || e.Size != int64(len(data)) {
		t.Fatalf("size %d %v", e.Size, err)
	}
	var out bytes.Buffer
	if _, _, err := v.ReadFile("/Docs/big.bin", &out); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("read: %v", err)
	}
	out.Reset()
	if _, _, err := v.ReadFile("/"+longDir+"/inner.txt", &out); err != nil || out.String() != "inner" {
		t.Fatalf("long dir read: %v %q", err, out.String())
	}
	if _, err := v.WriteFile("/Docs/big.bin", strings.NewReader("x")); !errors.Is(err, ErrExists) {
		t.Fatalf("overwrite: %v", err)
	}
	if err := v.Mkdir("/Docs"); !errors.Is(err, ErrExists) {
		t.Fatalf("mkdir twice: %v", err)
	}
	// Cleartext names never appear in the vault folder.
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if strings.Contains(p, "Docs") || strings.Contains(p, "big.bin") || strings.Contains(p, ".covey-") {
			t.Errorf("leaked name or temporary file: %s", p)
		}
		return nil
	})
	for _, bad := range []string{"/../x", "/a/./b", "/a\x00", "/Docs/.."} {
		if _, err := v.WriteFile(bad, strings.NewReader("x")); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestVaultMoveRenameRemove(t *testing.T) {
	_, v := newVault(t)
	v.Mkdir("/A")
	v.Mkdir("/A/B")
	v.Mkdir("/C")
	v.WriteFile("/A/B/f.txt", strings.NewReader("payload"))
	long := strings.Repeat("n", 230)
	// short -> long -> short across folders, preserving content.
	if err := v.Move("/A/B/f.txt", "/C", long); err != nil {
		t.Fatal(err)
	}
	if err := v.Move("/C/"+long, "/A", "g.txt"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, _, err := v.ReadFile("/A/g.txt", &out); err != nil || out.String() != "payload" {
		t.Fatalf("moved read %v %q", err, out.String())
	}
	if got := strings.Join(names(t, v, "/C"), ","); got != "" {
		t.Fatalf("C not empty: %s", got)
	}
	if err := v.Move("/A", "/A/B", ""); err == nil {
		t.Fatal("moved folder into itself")
	}
	if err := v.Move("/A", "/C", "Renamed"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(t, v, "/C/Renamed"), ","); got != "d:B,f:g.txt" {
		t.Fatalf("moved folder: %s", got)
	}
	v.WriteFile("/C/Renamed/B/deep.txt", strings.NewReader("deep"))
	if err := v.Move("/C/Renamed/g.txt", "/C/Renamed/B", "deep.txt"); !errors.Is(err, ErrExists) {
		t.Fatalf("move over existing: %v", err)
	}
	if _, _, err := v.ReadFile("/C/Renamed/g.txt", &bytes.Buffer{}); err != nil {
		t.Fatalf("source lost after refused move: %v", err)
	}
	contentDir := v.keys.dirPath(mustResolve(t, v, "/C/Renamed/B").dirID)
	if err := v.Remove("/C"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(v.root.Name(), contentDir)); !os.IsNotExist(err) {
		t.Fatalf("orphaned content dir: %v", err)
	}
	if got := strings.Join(names(t, v, "/"), ","); got != "" {
		t.Fatalf("root not empty: %s", got)
	}
}

func mustResolve(t *testing.T, v *Vault, p string) node {
	n, err := v.resolve(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestVaultTamperAndForeignFiles(t *testing.T) {
	dir, v := newVault(t)
	v.WriteFile("/f.bin", bytes.NewReader(bytes.Repeat([]byte("z"), 70000)))
	n := mustResolve(t, v, "/f.bin")
	full := filepath.Join(dir, n.payload())
	raw, _ := os.ReadFile(full)
	raw[headerSize+100] ^= 1
	os.WriteFile(full, raw, 0o600)
	if _, _, err := v.ReadFile("/f.bin", &bytes.Buffer{}); err == nil {
		t.Fatal("tampered chunk accepted")
	}
	raw[headerSize+100] ^= 1
	os.WriteFile(full, raw[:len(raw)-5], 0o600)
	if _, _, err := v.ReadFile("/f.bin", &bytes.Buffer{}); err == nil {
		t.Fatal("truncated chunk accepted")
	}
	// Foreign and escaping entries in a content dir are ignored.
	rootDir := filepath.Join(dir, v.keys.dirPath(""))
	os.WriteFile(filepath.Join(rootDir, "notes.txt"), []byte("x"), 0o600)
	os.Symlink("/etc", filepath.Join(rootDir, v.keys.encryptName("etc", "")))
	if got := strings.Join(names(t, v, "/"), ","); got != "f:f.bin" {
		t.Fatalf("listing: %s", got)
	}
	if _, err := v.List("/etc"); err == nil {
		t.Fatal("followed a symbolic link out of the vault")
	}
}

func TestChangePassphraseAndTransfer(t *testing.T) {
	dir, v := newVault(t)
	src := filepath.Join(t.TempDir(), "Photos")
	os.MkdirAll(filepath.Join(src, "2026"), 0o755)
	os.WriteFile(filepath.Join(src, "a.jpg"), []byte("jpeg"), 0o644)
	os.WriteFile(filepath.Join(src, "2026", "b.jpg"), []byte("jpeg2"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(src, "link"))
	var sum Summary
	if err := v.Import(context.Background(), src, "/", &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Files != 2 || sum.Folders != 2 || sum.Skipped != 1 {
		t.Fatalf("import summary %+v", sum)
	}
	if err := v.Import(context.Background(), src, "/", &Summary{}); !errors.Is(err, ErrExists) {
		t.Fatalf("re-import: %v", err)
	}
	out := t.TempDir()
	sum = Summary{}
	if err := v.Export(context.Background(), "/Photos", out, &sum); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "Photos", "2026", "b.jpg")); string(b) != "jpeg2" || sum.Files != 2 {
		t.Fatalf("export %q %+v", b, sum)
	}
	if err := v.Export(context.Background(), "/Photos/a.jpg", filepath.Join(out, "Photos"), &Summary{}); !errors.Is(err, ErrExists) {
		t.Fatalf("export overwrite: %v", err)
	}
	if err := ChangePassphrase(dir, pass, "a new long passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := Unlock(dir, pass); err == nil {
		t.Fatal("old passphrase still works")
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, MasterkeyName+"*.bkup")); len(matches) != 0 {
		t.Fatalf("a masterkey backup keeps the old passphrase working: %v", matches)
	}
	keys, err := Unlock(dir, "a new long passphrase")
	if err != nil {
		t.Fatal(err)
	}
	v2, err := Open(dir, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer v2.Close()
	if got := strings.Join(names(t, v2, "/Photos"), ","); got != "d:2026,f:a.jpg" {
		t.Fatalf("after passphrase change: %s", got)
	}
}

func TestCleartextSize(t *testing.T) {
	for plain, cipher := range map[int64]int64{0: 68, 1: 68 + 29, chunkPlain: 68 + chunkCipher, chunkPlain + 1: 68 + chunkCipher + 29} {
		if got, err := CleartextSize(cipher); err != nil || got != plain {
			t.Errorf("%d -> %d %v", cipher, got, err)
		}
	}
}

func TestFileReaderRandomAccess(t *testing.T) {
	_, v := newVault(t)
	data := make([]byte, chunkPlain*3+777)
	rand.Read(data)
	if _, err := v.WriteFile("/movie.mp4", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	r, err := v.OpenReader("/movie.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Size() != int64(len(data)) {
		t.Fatalf("size %d", r.Size())
	}
	for _, span := range [][2]int{{0, 10}, {chunkPlain - 5, 20}, {chunkPlain * 2, chunkPlain + 100}, {len(data) - 50, 50}, {12345, 1}} {
		if _, err := r.Seek(int64(span[0]), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, span[1])
		if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, data[span[0]:span[0]+span[1]]) {
			t.Fatalf("span %v: %v", span, err)
		}
	}
	r.Seek(0, io.SeekEnd)
	if n, err := r.Read(make([]byte, 10)); n != 0 || err != io.EOF {
		t.Fatalf("read at end: %d %v", n, err)
	}
	r.Seek(0, io.SeekStart)
	all, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(all, data) {
		t.Fatalf("read all: %v", err)
	}
}

func TestMovedFolderKeepsOneNodeAndLongNames(t *testing.T) {
	_, v := newVault(t)
	v.Mkdir("/A")
	v.Mkdir("/B")
	v.WriteFile("/A/f.txt", strings.NewReader("one"))
	id := mustResolve(t, v, "/A").dirID
	long := strings.Repeat("L", 230)
	for _, step := range []struct{ from, to, name string }{
		{"/A", "/B", ""},        // short -> short
		{"/B/A", "/", long},     // short -> long
		{"/" + long, "/B", "Z"}, // long -> short
	} {
		if err := v.Move(step.from, step.to, step.name); err != nil {
			t.Fatalf("move %s: %v", step.from, err)
		}
	}
	n := mustResolve(t, v, "/B/Z")
	if n.dirID != id {
		t.Fatalf("folder ID changed: %s != %s", n.dirID, id)
	}
	if got := strings.Join(names(t, v, "/"), ","); got != "d:B" {
		t.Fatalf("a second node was left behind: %s", got)
	}
	var out bytes.Buffer
	if _, _, err := v.ReadFile("/B/Z/f.txt", &out); err != nil || out.String() != "one" {
		t.Fatalf("content after moves: %v %q", err, out.String())
	}
	v.Mkdir("/C")
	if err := v.Move("/B/Z", "/", "C"); !errors.Is(err, ErrExists) {
		t.Fatalf("folder move over an existing one: %v", err)
	}
	if _, err := v.resolve("/B/Z"); err != nil {
		t.Fatalf("refused move lost the folder: %v", err)
	}
}

func TestFolderPointingAtTheRootIsRejected(t *testing.T) {
	dir, v := newVault(t)
	v.Mkdir("/keep")
	v.WriteFile("/keep/f.txt", strings.NewReader("data"))
	v.Mkdir("/evil")
	n := mustResolve(t, v, "/evil")
	// A damaged or hostile vault: the folder claims the root's (empty) ID.
	if err := os.WriteFile(filepath.Join(dir, n.nodePath(), "dir.c9r"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove("/evil"); err == nil {
		t.Fatal("removed a folder that claims the root ID")
	}
	var out bytes.Buffer
	if _, _, err := v.ReadFile("/keep/f.txt", &out); err != nil || out.String() != "data" {
		t.Fatalf("vault contents lost: %v", err)
	}
}

func TestRemoveStopsAtAFolderThatPointsAtItsAncestor(t *testing.T) {
	dir, v := newVault(t)
	v.Mkdir("/top")
	v.Mkdir("/top/loop")
	v.Mkdir("/other")
	v.WriteFile("/other/f.txt", strings.NewReader("x"))
	top := mustResolve(t, v, "/top")
	loop := mustResolve(t, v, "/top/loop")
	if err := os.WriteFile(filepath.Join(dir, loop.nodePath(), "dir.c9r"), []byte(top.dirID), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove("/top"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(t, v, "/"), ","); got != "d:other" {
		t.Fatalf("after remove: %s", got)
	}
}
