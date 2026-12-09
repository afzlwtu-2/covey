package appbackup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(body), 0o600))
}

func copySnapshot(src string) func(string) error {
	return func(dst string) error {
		raw, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, raw, 0o600)
	}
}

// oldState mimics the old Android package; newState the renamed one.
func fixture(t *testing.T) (oldState, newState string) {
	base := t.TempDir()
	oldState = filepath.Join(base, "a/data/user/0/com.example.old/files/covey")
	newState = filepath.Join(base, "b/data/user/0/com.termux/files/covey")
	must(t, os.MkdirAll(oldState, 0o700))
	must(t, os.MkdirAll(newState, 0o700))
	write(t, filepath.Join(oldState, "state.db"), "DB identity-key")
	write(t, filepath.Join(oldState, "state.db-wal"), "live wal")
	write(t, filepath.Join(oldState, "vaults.json"), `[{"path":"`+filepath.Dir(filepath.Dir(oldState))+`/files/terminal/files/home/v"}]`)
	write(t, filepath.Join(oldState, "tailnet/tailscaled.state"), "node-key")
	write(t, filepath.Join(oldState, "tailnet/tailnet.sock"), "socket")
	write(t, filepath.Join(oldState, "password-vaults/abc/masterkey.cryptomator"), "sealed")
	write(t, filepath.Join(oldState, "downloads/big.bin"), "received")
	write(t, filepath.Join(oldState, "agent-status.json"), `{"pid":1}`)
	write(t, filepath.Join(oldState, "public-share.lock"), "")
	write(t, filepath.Join(oldState, PrefsFile), `{"covey-settings":{"theme":"matte"}}`)
	return
}

func TestBackupRestoresAcrossPackageRename(t *testing.T) {
	oldState, newState := fixture(t)
	var buf bytes.Buffer
	report, err := Create(oldState, &buf, "correct horse", Options{
		DeviceMarker: "phone-1", Platform: "android", AppVersion: "1.0.13",
		Snapshot: copySnapshot(filepath.Join(oldState, "state.db")),
	})
	must(t, err)
	if len(report.XXH64) != 16 || report.Files < 4 {
		t.Fatalf("report %+v", report)
	}
	if bytes.Contains(buf.Bytes(), []byte("identity-key")) || bytes.Contains(buf.Bytes(), []byte("node-key")) {
		t.Fatal("the backup must be encrypted")
	}

	// The new install already has its own fresh data, including a WAL that
	// must not survive next to the restored database.
	write(t, filepath.Join(newState, "state.db"), "fresh")
	write(t, filepath.Join(newState, "state.db-wal"), "fresh wal")
	write(t, filepath.Join(newState, "downloads/new.bin"), "kept")
	write(t, filepath.Join(newState, "tailnet-agent.lock"), "")

	var pairsSeen [][2]string
	got, err := Restore(newState, bytes.NewReader(buf.Bytes()), "correct horse", RestoreOptions{
		DeviceMarker: "phone-1",
		Rewrite: func(db string, pairs [][2]string) (int, error) {
			pairsSeen = pairs
			return 0, nil
		},
	})
	must(t, err)
	if got.Manifest.AppVersion != "1.0.13" || !got.Prefs || got.PreRestore == "" {
		t.Fatalf("report %+v", got)
	}
	read := func(rel string) string {
		raw, err := os.ReadFile(filepath.Join(newState, rel))
		if err != nil {
			return "<missing>"
		}
		return string(raw)
	}
	if read("state.db") != "DB identity-key" || read("tailnet/tailscaled.state") != "node-key" {
		t.Fatal("identity and network state were not restored")
	}
	if read("state.db-wal") != "<missing>" {
		t.Fatal("an old WAL next to the restored database would corrupt it")
	}
	// Termux moved from files/terminal/files to Termux's own folders.
	if v := read("vaults.json"); !strings.Contains(v, "com.termux/files/home/v") || strings.Contains(v, "com.example.old") || strings.Contains(v, "terminal") {
		t.Fatalf("paths not rewritten: %s", v)
	}
	if read("tailnet/tailnet.sock") != "<missing>" || read("agent-status.json") != "<missing>" {
		t.Fatal("runtime files must not be restored")
	}
	if read("downloads/new.bin") != "kept" || read("downloads/big.bin") != "<missing>" {
		t.Fatal("received files are kept unless the backup includes them")
	}
	if read("tailnet-agent.lock") == "<missing>" {
		t.Fatal("runtime locks of this install stay in place")
	}
	if read(got.PreRestore+"/state.db") != "fresh" {
		t.Fatal("the replaced data must be kept aside")
	}
	found, layout := false, false
	for _, p := range pairsSeen {
		if p[0] == "/data/data/com.example.old/" && p[1] == "/data/data/com.termux/" {
			found = true
		}
		if p[0] == "/data/data/com.example.old/files/terminal/files/" && p[1] == "/data/data/com.termux/files/" {
			layout = !found
		}
	}
	if !found || !layout {
		t.Fatalf("missing /data/data rewrite: %v", pairsSeen)
	}
}

func TestRestoreRejectsBadInput(t *testing.T) {
	oldState, newState := fixture(t)
	var buf bytes.Buffer
	_, err := Create(oldState, &buf, "correct horse", Options{
		DeviceMarker: "phone-1", Platform: "android", IncludeReceived: true,
		Snapshot: copySnapshot(filepath.Join(oldState, "state.db")),
	})
	must(t, err)
	data := buf.Bytes()
	unchanged := func() {
		t.Helper()
		if entries, _ := os.ReadDir(newState); len(entries) != 0 {
			t.Fatalf("a failed restore changed the install: %v", entries)
		}
	}
	if _, err := Restore(newState, bytes.NewReader(data), "wrong horse!", RestoreOptions{DeviceMarker: "phone-1"}); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	unchanged()
	if _, err := Restore(newState, bytes.NewReader(data[:len(data)-40]), "correct horse", RestoreOptions{DeviceMarker: "phone-1"}); err == nil {
		t.Fatal("a truncated backup must fail")
	}
	unchanged()
	flipped := append([]byte{}, data...)
	flipped[len(flipped)/2] ^= 1
	if _, err := Restore(newState, bytes.NewReader(flipped), "correct horse", RestoreOptions{DeviceMarker: "phone-1"}); err == nil {
		t.Fatal("a corrupted backup must fail")
	}
	unchanged()
	if _, err := Restore(newState, bytes.NewReader(data), "correct horse", RestoreOptions{DeviceMarker: "phone-2"}); !errors.Is(err, ErrOtherDevice) {
		t.Fatalf("other device: %v", err)
	}
	unchanged()
	if _, err := Restore(newState, strings.NewReader("not a backup"), "correct horse", RestoreOptions{}); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("not a backup: %v", err)
	}
	report, err := Restore(newState, bytes.NewReader(data), "correct horse", RestoreOptions{DeviceMarker: "phone-2", AllowOtherDevice: true})
	must(t, err)
	if raw, _ := os.ReadFile(filepath.Join(newState, "downloads/big.bin")); string(raw) != "received" || !report.Manifest.Received {
		t.Fatal("received files were requested")
	}
	if _, err := Create(oldState, &bytes.Buffer{}, "short", Options{Snapshot: copySnapshot(filepath.Join(oldState, "state.db"))}); err == nil {
		t.Fatal("short passphrases must be refused")
	}
}

func TestLargeFileSpansChunks(t *testing.T) {
	oldState, newState := fixture(t)
	big := strings.Repeat("0123456789abcdef", 300_000) // ~4.8 MiB, several chunks
	write(t, filepath.Join(oldState, "syncthing-v1/index.db"), big)
	var buf bytes.Buffer
	_, err := Create(oldState, &buf, "correct horse", Options{Snapshot: copySnapshot(filepath.Join(oldState, "state.db"))})
	must(t, err)
	_, err = Restore(newState, bytes.NewReader(buf.Bytes()), "correct horse", RestoreOptions{})
	must(t, err)
	if raw, _ := os.ReadFile(filepath.Join(newState, "syncthing-v1/index.db")); string(raw) != big {
		t.Fatal("large file changed")
	}
}
