// Tests for atomic file writes and shared string helpers in package fileutil.
package fileutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAtomicAndSyncDir(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")

	if err := WriteAtomic(target, []byte("first"), 0o600); err != nil {
		t.Fatalf("WriteAtomic: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "first" {
		t.Fatalf("got %q, want %q", got, "first")
	}
	st, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", st.Mode().Perm())
	}

	if err := WriteAtomicSyncDir(target, []byte("second"), 0o640); err != nil {
		t.Fatalf("WriteAtomicSyncDir: %v", err)
	}
	got, _ = os.ReadFile(target)
	if string(got) != "second" {
		t.Fatalf("got %q, want %q", got, "second")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %d entries", len(entries))
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := FirstNonEmpty("", "   ", "\t\n", "alpha", "beta"); got != "alpha" {
		t.Fatalf("got %q, want alpha", got)
	}
	if got := FirstNonEmpty("", "  "); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}
