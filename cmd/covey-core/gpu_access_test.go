// Tests for the GPU helper install: copy only on change, atomic replace, executable mode.
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallIfDifferent(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "bin", "covey-gpu-pmu")
	if err := os.WriteFile(src, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := installIfDifferent(src, dst); err != nil || !changed {
		t.Fatalf("first install: changed %v err %v", changed, err)
	}
	if st, err := os.Stat(dst); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("installed helper must be 0755: %v %v", st, err)
	}
	if changed, err := installIfDifferent(src, dst); err != nil || changed {
		t.Fatalf("same bytes must keep the file (and its capability): changed %v err %v", changed, err)
	}
	_ = os.WriteFile(src, []byte("v2"), 0o644)
	if changed, err := installIfDifferent(src, dst); err != nil || !changed {
		t.Fatalf("new bytes must replace: changed %v err %v", changed, err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2" {
		t.Fatalf("got %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "bin", ".covey-gpu-pmu.*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestGPUHelperSourceSkipsInstalledCopy(t *testing.T) {
	state := t.TempDir()
	if got := gpuHelperSource(state); got != "" && filepath.Dir(got) == filepath.Join(state, "bin") {
		t.Fatalf("the installed copy must never be its own source: %s", got)
	}
	app := filepath.Join(state, "app")
	_ = os.MkdirAll(app, 0o755)
	_ = os.WriteFile(filepath.Join(app, "covey-gpu-pmu"), []byte("x"), 0o755)
	if got := gpuHelperSource(state); got == "" {
		t.Fatal("the bundle's helper must be found")
	}
}
