// Checks that the SSH host key stays the same across Termux setup and on storage without hard links.
package hostkeys

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestPersistedSSHHostKeySurvivesLateTermuxSetup(t *testing.T) {
	dir := t.TempDir()
	stateKey := filepath.Join(dir, "covey", "key")
	termuxKey := filepath.Join(dir, "termux", "key")
	original, err := persistedHostKey(stateKey, termuxKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := persistedHostKey(termuxKey); err != nil {
		t.Fatal(err)
	}
	afterSetup, err := persistedHostKey(stateKey, termuxKey)
	if err != nil {
		t.Fatal(err)
	}
	if ssh.FingerprintSHA256(original.PublicKey()) != ssh.FingerprintSHA256(afterSetup.PublicKey()) {
		t.Fatal("Termux setup changed the pinned SSH host key")
	}
}

func TestPersistedSSHHostKeyWithoutHardLinks(t *testing.T) {
	linkFile = func(string, string) error { return &os.LinkError{Op: "link", Err: syscall.EACCES} }
	t.Cleanup(func() { linkFile = os.Link })
	path := filepath.Join(t.TempDir(), "ssh", "key")
	first, err := persistedHostKey(path)
	if err != nil {
		t.Fatalf("host key must be created when hard links are refused: %v", err)
	}
	second, err := persistedHostKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if ssh.FingerprintSHA256(first.PublicKey()) != ssh.FingerprintSHA256(second.PublicKey()) {
		t.Fatal("host key changed between loads")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("host key file mode: %v %v", st, err)
	}
}
