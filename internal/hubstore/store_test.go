package hubstore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	s := Open(filepath.Join(root, "hub", "secrets"), filepath.Join(root, "state", "hub-device.key"))
	s.ScryptN = 1 << 10
	return s, root
}

func TestSetupUnlockAndValues(t *testing.T) {
	s, root := newStore(t)
	if st := s.Status(); st.Exists {
		t.Fatal("store exists before setup")
	}
	if _, err := s.Setup("12345"); !errors.Is(err, ErrWeakPIN) {
		t.Fatalf("short PIN: %v", err)
	}
	rec, err := s.Setup("246810")
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.ReplaceAll(rec, "-", "")) != 32 {
		t.Fatalf("recovery key %q", rec)
	}
	if _, err := s.Setup("246810"); !errors.Is(err, ErrExists) {
		t.Fatalf("second setup: %v", err)
	}
	// Writing needs no PIN; reading does.
	e, err := s.Put(Entry{Name: "appwrite/prod.key", Kind: KindToken, Note: "server key"}, []byte("s3cret-value"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Value("appwrite/prod.key"); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked read: %v", err)
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Name != "appwrite/prod.key" || list[0].Size != 12 {
		t.Fatalf("list %v %v", list, err)
	}
	// Nothing on disk holds the value or the name in plaintext.
	_ = filepath.Walk(filepath.Join(root, "hub"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte("s3cret-value")) || (filepath.Base(p) != "activity.jsonl" && bytes.Contains(b, []byte("appwrite"))) {
			t.Errorf("%s holds plaintext", p)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", p, info.Mode().Perm())
		}
		return nil
	})
	if err := s.Unlock("111111", "chat:a", time.Time{}); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("wrong PIN: %v", err)
	}
	if err := s.Unlock("246810", "chat:a", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !s.Allowed("chat:a") || s.Allowed("chat:b") || s.Allowed("") {
		t.Fatal("chat grant leaks")
	}
	_, v, err := s.Value("appwrite/prod.key")
	if err != nil || string(v) != "s3cret-value" {
		t.Fatalf("value %q %v", v, err)
	}
	// Replacing keeps the ID; nil keeps the value.
	e2, err := s.Put(Entry{Name: "appwrite/prod.key", Kind: KindToken, Note: "rotated"}, nil)
	if err != nil || e2.ID != e.ID || e2.Size != 12 {
		t.Fatalf("metadata update %v %v", e2, err)
	}
	// A chat that already knows the store still needs the right PIN.
	if err := s.Unlock("999999", "chat:b", time.Time{}); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("wrong PIN while open: %v", err)
	}
	s.Revoke("chat:a")
	if st := s.Status(); st.Open || st.Count != 1 {
		t.Fatalf("status after revoke %+v", st)
	}
	if err := s.Delete("appwrite/prod.key"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Find("appwrite/prod.key"); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted entry still found")
	}
}

func TestGrantsExpireAndRebind(t *testing.T) {
	s, _ := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	if _, err := s.Setup("135790"); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlock("135790", "", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !s.Allowed("chat:x") {
		t.Fatal("device unlock does not cover chats")
	}
	if st := s.Status(); !st.Unlocked || st.Until != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("status %+v", st)
	}
	now = now.Add(2 * time.Hour)
	if s.Allowed("chat:x") || s.Status().Open {
		t.Fatal("grant outlived its time")
	}
	if err := s.Unlock("135790", "ticket:t1", now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !s.Rebind("ticket:t1", "chat:new") || !s.Allowed("chat:new") || s.Granted("ticket:t1") {
		t.Fatal("ticket did not move to the chat")
	}
	now = now.Add(time.Hour)
	if !s.Allowed("chat:new") {
		t.Fatal("chat grant should last until the chat stops")
	}
	s.Lock()
	if s.Allowed("chat:new") {
		t.Fatal("Lock left a grant")
	}
}

func TestWrongPINDelay(t *testing.T) {
	s, _ := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	if _, err := s.Setup("123456"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.Unlock("000000", "", time.Time{}); !errors.Is(err, ErrWrongPIN) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	var we *WaitError
	if err := s.Unlock("000000", "", time.Time{}); !errors.As(err, &we) {
		t.Fatalf("third wrong PIN: %v", err)
	}
	// Even the right PIN waits.
	if err := s.Unlock("123456", "", time.Time{}); !errors.As(err, &we) {
		t.Fatalf("right PIN during the wait: %v", err)
	}
	now = now.Add(31 * time.Second)
	if err := s.Unlock("123456", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.Failures != 0 {
		t.Fatalf("failures not reset: %+v", st)
	}
	if pinDelay(20) != time.Hour {
		t.Fatal("delay is capped at an hour")
	}
}

func TestRecoveryOnNewDeviceAndChangePIN(t *testing.T) {
	s, root := newStore(t)
	rec, err := s.Setup("112233")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(Entry{Name: "ssh-creds/me@10.0.0.1_2222", Kind: KindSSH, User: "me", Host: "10.0.0.1"}, []byte("pw")); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePIN("000000", "445566"); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("change with wrong PIN: %v", err)
	}
	if err := s.ChangePIN("112233", "445566"); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlock("112233", "", time.Time{}); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("old PIN: %v", err)
	}
	// The store moves to a device without the key: names need the recovery key.
	s2 := Open(s.Dir(), filepath.Join(root, "other", "hub-device.key"))
	s2.ScryptN = 1 << 10
	if _, err := s2.List(); !errors.Is(err, ErrRecovery) {
		t.Fatalf("list on a new device: %v", err)
	}
	if st := s2.Status(); !st.NeedsRecovery {
		t.Fatalf("status %+v", st)
	}
	if err := s2.Recover("AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA", "778899", "", time.Time{}); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong recovery key: %v", err)
	}
	if err := s2.Recover(strings.NewReplacer("O", "0", "I", "1", "B", "8").Replace(strings.ToLower(rec)), "778899", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	_, v, err := s2.Value("ssh-creds/me@10.0.0.1_2222")
	if err != nil || string(v) != "pw" {
		t.Fatalf("value after recovery %q %v", v, err)
	}
	s2.Lock()
	if err := s2.Unlock("778899", "", time.Time{}); err != nil {
		t.Fatalf("new PIN on the new device: %v", err)
	}
	// The first device's key no longer opens the index (the new device rewrapped it).
	if _, err := s.List(); !errors.Is(err, ErrRecovery) {
		t.Fatalf("old device after recovery elsewhere: %v", err)
	}
}

func TestLeases(t *testing.T) {
	s, _ := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	if _, err := s.Setup("123456"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(Entry{Name: "google/oauth", Kind: KindToken, Rotating: true}, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeLease("google/oauth", "laptop", "Laptop", "c1", 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	var iu *InUseError
	if _, err := s.TakeLease("google/oauth", "phone", "Phone", "c2", time.Minute); !errors.As(err, &iu) || iu.HolderName != "Laptop" {
		t.Fatalf("second holder: %v", err)
	}
	if err := s.CheckUse("google/oauth", "phone"); !errors.As(err, &iu) {
		t.Fatal("other device may use a leased token")
	}
	if err := s.CheckUse("google/oauth", "laptop"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseLease("google/oauth", "phone", false); !errors.As(err, &iu) {
		t.Fatal("another device released the lease")
	}
	now = now.Add(31 * time.Minute)
	if _, err := s.TakeLease("google/oauth", "phone", "Phone", "c2", time.Minute); err != nil {
		t.Fatalf("expired lease still held: %v", err)
	}
	if err := s.ReleaseLease("google/oauth", "phone", false); err != nil {
		t.Fatal(err)
	}
	if len(s.Leases()) != 0 {
		t.Fatal("lease left after release")
	}
}

func TestImportInboxAndFileLeases(t *testing.T) {
	s, root := newStore(t)
	src := filepath.Join(root, "agent-secrets")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(src, "ssh-creds"), 0o700))
	must(os.MkdirAll(filepath.Join(root, "linked", "appwrite"), 0o700))
	must(os.Symlink(filepath.Join(root, "linked"), filepath.Join(src, "gymfi")))
	must(os.WriteFile(filepath.Join(src, "ssh-creds", "ann@10.1.1.1_2200"), []byte("pw1"), 0o600))
	must(os.WriteFile(filepath.Join(root, "linked", "appwrite", "api-key"), []byte("k1"), 0o600))
	must(os.WriteFile(filepath.Join(src, "notes.md.bak-1"), []byte("old"), 0o600))
	must(os.WriteFile(filepath.Join(src, "README.md"), []byte("readme"), 0o600))
	if _, err := s.Setup("123456"); err != nil {
		t.Fatal(err)
	}
	res, err := s.Import(src)
	if err != nil || len(res.Added) != 2 || len(res.Skipped) != 1 {
		t.Fatalf("import %+v %v", res, err)
	}
	e, err := s.Find("ssh-creds/ann@10.1.1.1_2200")
	if err != nil || e.Kind != KindSSH || e.User != "ann" || e.Host != "10.1.1.1" || e.Port != "2200" {
		t.Fatalf("ssh entry %+v %v", e, err)
	}
	if _, err := os.Stat(filepath.Join(src, "ssh-creds", "ann@10.1.1.1_2200")); err != nil {
		t.Fatal("import removed the original")
	}
	if res, _ := s.Import(src); len(res.Added) != 0 {
		t.Fatal("second import added duplicates")
	}
	must(os.WriteFile(filepath.Join(s.InboxDir(), "cloudflare__token"), []byte("cf"), 0o600))
	done, err := s.SweepInbox()
	if err != nil || len(done) != 1 || done[0] != "cloudflare/token" {
		t.Fatalf("inbox %v %v", done, err)
	}
	if _, err := os.Stat(filepath.Join(s.InboxDir(), "cloudflare__token")); !os.IsNotExist(err) {
		t.Fatal("inbox plaintext left behind")
	}
	must(s.Unlock("123456", "", time.Time{}))
	if _, v, err := s.Value("cloudflare/token"); err != nil || string(v) != "cf" {
		t.Fatalf("inbox value %q %v", v, err)
	}
	if len(s.Recent(10)) < 2 {
		t.Fatal("import and inbox not logged")
	}
	leases := filepath.Join(root, "run", "covey-secrets")
	p, _, err := WriteLeaseFile(leases, "../../id_ed25519", []byte("key"), time.Hour)
	if err != nil || filepath.Base(p) != "id_ed25519" || !strings.HasPrefix(p, leases) {
		t.Fatalf("lease file %q %v", p, err)
	}
	if st, _ := os.Stat(filepath.Dir(p)); st.Mode().Perm() != 0o700 {
		t.Fatal("lease folder is not private")
	}
	if SweepFiles(leases, false) != 0 {
		t.Fatal("sweep removed a live lease")
	}
	if err := ReleaseFile(leases, "/etc/passwd"); err == nil {
		t.Fatal("released a path outside the leases")
	}
	if SweepFiles(leases, true) != 1 {
		t.Fatal("start-up sweep kept a lease")
	}
}

func TestNames(t *testing.T) {
	for _, n := range []string{"a", "ssh-creds/u@1.2.3.4_22", "gymfi/appwrite/api-key", "x:y+z"} {
		if !ValidName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", "/abs", "a/../b", "dir/", "sp ace", "new\nline"} {
		if ValidName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}

// Removing the plain copies deletes only files whose stored value matches, inside the folder:
// a symlinked project folder, a changed file and backups stay.
func TestRemoveImportedKeepsWhatOthersRead(t *testing.T) {
	s, root := newStore(t)
	src := filepath.Join(root, "agent-secrets")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(src, "ssh-creds"), 0o700))
	must(os.MkdirAll(filepath.Join(src, "cloudflare"), 0o700))
	must(os.MkdirAll(filepath.Join(root, "linked", "appwrite"), 0o700))
	must(os.Symlink(filepath.Join(root, "linked"), filepath.Join(src, "gymfi")))
	must(os.WriteFile(filepath.Join(src, "ssh-creds", "ann@10.1.1.1"), []byte("pw1"), 0o600))
	must(os.WriteFile(filepath.Join(src, "cloudflare", "token"), []byte("cf"), 0o600))
	must(os.WriteFile(filepath.Join(root, "linked", "appwrite", "api-key"), []byte("k1"), 0o600))
	must(os.WriteFile(filepath.Join(src, "notes.md.bak-1"), []byte("old"), 0o600))
	must(os.WriteFile(filepath.Join(src, "README.md"), []byte("readme"), 0o600))
	if _, err := s.Setup("123456"); err != nil {
		t.Fatal(err)
	}
	res, err := s.Import(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveImported(src, &res); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked: %v", err)
	}
	must(s.Unlock("123456", "", time.Time{}))
	// Changed after the import: the plain file differs from the store and stays.
	must(os.WriteFile(filepath.Join(src, "cloudflare", "token"), []byte("cf2"), 0o600))
	must(s.RemoveImported(src, &res))
	if len(res.Removed) != 1 || res.Removed[0] != "ssh-creds/ann@10.1.1.1" {
		t.Fatalf("removed %v kept %v", res.Removed, res.Kept)
	}
	for _, p := range []string{"ssh-creds"} {
		if _, err := os.Lstat(filepath.Join(src, p)); err == nil {
			t.Fatalf("%s left", p)
		}
	}
	for _, p := range []string{filepath.Join(src, "cloudflare", "token"), filepath.Join(src, "notes.md.bak-1"),
		filepath.Join(root, "linked", "appwrite", "api-key"), filepath.Join(src, "gymfi")} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s removed: %v", p, err)
		}
	}
	// Once the folder holds only matching files and its README, it goes entirely.
	must(os.Remove(filepath.Join(src, "cloudflare", "token")))
	must(os.Remove(filepath.Join(src, "notes.md.bak-1")))
	must(os.Remove(filepath.Join(src, "gymfi")))
	must(s.RemoveImported(src, &ImportResult{}))
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("folder left: %v", err)
	}
}
