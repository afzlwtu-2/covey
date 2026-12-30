// Tests the copy step of self-install: a new program replaces the old one and an installed one stays as it is.
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallCoreReplacesTheProgram(t *testing.T) {
	dir := t.TempDir()
	self, bin := filepath.Join(dir, "download"), filepath.Join(dir, "state", "bin", "covey-core")
	for _, content := range []string{"first", "second"} {
		if err := os.WriteFile(self, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := installCore(self, bin); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(bin)
		if err != nil || string(got) != content {
			t.Fatalf("installed %q, %v", got, err)
		}
		if st, _ := os.Stat(bin); st.Mode().Perm() != 0o755 {
			t.Fatalf("mode %v", st.Mode())
		}
	}
	if err := installCore(bin, bin); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(bin); string(got) != "second" {
		t.Fatalf("installing itself left %q", got)
	}
}
