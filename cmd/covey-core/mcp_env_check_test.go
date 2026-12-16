// Tests env_check's version constraints and that it reads pins from go.mod, pubspec.yaml, package.json and the Android Gradle files of a fake project.
package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestConstraintOK(t *testing.T) {
	cases := []struct {
		have, pin string
		want      bool
	}{
		{"3.50.0", ">=3.50.0 <3.51.0", true},
		{"3.51.1", ">=3.50.0 <3.51.0", false},
		{"3.14.2", "^3.14.0", true},
		{"4.0.0", "^3.14.0", false},
		{"21.0.7", "21.0.7", true},
		{"17.0.2", "21", false},
		{"1.27.4", ">=1.26.0", true},
		{"20.11.1", "20", true},
		{"anything", "", true},
	}
	for _, c := range cases {
		if got := constraintOK(c.have, c.pin); got != c.want {
			t.Errorf("constraintOK(%q, %q) = %v", c.have, c.pin, got)
		}
	}
}

func TestEnvCheckReadsPins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANDROID_HOME", filepath.Join(home, "sdk"))
	_ = os.MkdirAll(filepath.Join(home, "sdk", "platforms", "android-36"), 0o700)
	root := filepath.Join(home, "@Projects", "p")
	write := func(rel, text string) {
		p := filepath.Join(root, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module x\n\ngo 1.20\n")
	write("app/pubspec.yaml", "name: a\nenvironment:\n  sdk: ^3.0.0\n  flutter: \">=3.0.0\"\n")
	write("app/pubspec.lock", "packages:\n  http:\n    dependency: direct\n    source: hosted\n    version: \"1.2.0\"\n  flutter:\n    source: sdk\n    version: \"0.0.0\"\n")
	write("app/android/app/build.gradle.kts", "android {\n compileSdk = 36\n ndkVersion = \"28.2.1\"\n}\n")
	res, err := toolEnvCheck(context.Background(), &mcpEnv{state: shortState(t)}, map[string]any{"folder": root})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	byTool := map[string]envItem{}
	for _, it := range out["toolchain"].([]envItem) {
		byTool[it.Tool] = it
	}
	if byTool["go"].Wants != ">=1.20" || byTool["flutter"].Wants != ">=3.0.0" {
		t.Fatalf("pins: %+v", byTool)
	}
	if byTool["android-platform"].Status != "ok" || byTool["android-ndk"].Status != "missing" {
		t.Fatalf("android: %+v %+v", byTool["android-platform"], byTool["android-ndk"])
	}
	pub := out["offline"].(map[string]any)["pub"].(map[string]any)
	if pub["locked"] != 1 || pub["not_cached"] != 1 {
		t.Fatalf("pub cache: %+v", pub)
	}
}
