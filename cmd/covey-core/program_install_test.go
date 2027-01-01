// Checks which packages an installation asks the repositories for.
package main

import (
	"covey/internal/addonpack"
	"covey/internal/features"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// An update from a Covey with everything inside turns every add-on on. One package that is not
// built for the device's system would keep all the others from being downloaded.
func TestEverythingOnAsksOnlyForPackagesThatAreBuilt(t *testing.T) {
	script, err := os.ReadFile("../../scripts/build_core.sh")
	if err != nil {
		t.Fatal(err)
	}
	built := strings.Fields(string(regexp.MustCompile(`(?m)^programs=\((.*)\)$`).FindSubmatch(script)[1]))
	for _, target := range []string{"linux-x86_64", "linux-aarch64", "android-aarch64", "android-x86_64"} {
		android := strings.HasPrefix(target, "android-")
		inside := map[string]bool{"terminal": android}
		needed := neededPackagesOn(target, features.Default(true).Enabled, inside)
		if len(needed) < 15 {
			t.Errorf("%s asks for %d packages only", target, len(needed))
		}
		for _, p := range needed {
			_, kind, _ := addonpack.Split(p.id)
			if addonpack.IsProgram(kind) && (!slices.Contains(built, kind) || android && (kind == "tray" || kind == "terminal")) {
				t.Errorf("%s asks for %s, which is not built", target, p.id)
			}
		}
	}
}
