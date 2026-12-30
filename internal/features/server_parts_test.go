// Checks which server parts follow a device's add-ons and that adding or removing them leaves no half-on service.
package features

import (
	"slices"
	"testing"
)

func TestServerPartsAreRealAndSettle(t *testing.T) {
	for _, p := range ServerParts {
		if _, ok := Find(p.ID); !ok || p.Name == "" || p.About == "" {
			t.Errorf("%+v", p)
		}
		if _, ok := Find(p.For); !ok {
			t.Errorf("%s follows an unknown add-on", p.ID)
		}
	}
	if got := NeedServer([]string{"voice", "agents", "files", "codex"}); !slices.Equal(got, []string{"files", "agents"}) {
		t.Fatal(got)
	}
	bare := Default(false)
	for _, wants := range [][]string{{"files"}, {"agents"}, {"files", "sync"}, {"monitor", "terminal", "developer"}} {
		parts := PartsFor(wants)
		on, err := bare.ChangeServerParts(parts, nil)
		if err != nil || on.Revision != bare.Revision+1 || len(on.Enabled) < len(parts) {
			t.Fatal(wants, on, err)
		}
		if again, _ := on.ChangeServerParts(parts, nil); again.Revision != on.Revision {
			t.Fatal("a repeat counts as a change")
		}
		off, err := on.ChangeServerParts(nil, parts)
		if err != nil || len(off.Enabled) != 0 {
			t.Fatalf("%v left %v: %v", wants, off.Enabled, err)
		}
	}
	// Folder sync needs Files, so Files stays until sync goes too.
	both, _ := bare.ChangeServerParts(PartsFor([]string{"files", "sync"}), nil)
	if left, err := both.ChangeServerParts(nil, []string{"files.host", "files.receive"}); err != nil || !slices.Equal(left.Enabled, []string{"files", "sync"}) {
		t.Fatal(left, err)
	}
	// On a full server the agent CLIs go with the part they depend on; unrelated services stay.
	full, err := Default(true).ChangeServerParts(nil, []string{"agents.host"})
	if err != nil || full.Has("agents") || full.Has("codex") || !full.Has("files.host") || !full.Has("vaults") {
		t.Fatal(full, err)
	}
}
