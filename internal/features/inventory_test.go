// Verify dependency resolution and refusal of malformed or incompatible inventories.
package features

import (
	"slices"
	"testing"
)

func TestDependencies(t *testing.T) {
	if err := ValidateCatalog(Catalog); err != nil {
		t.Fatal(err)
	}
	child := Catalog[slices.IndexFunc(Catalog, func(d Descriptor) bool { return d.Parent != "" })]
	for _, list := range [][]Descriptor{{child}, {Catalog[0], Catalog[0]}, {{ID: "a", Name: "A", Parent: "b", Role: "local", About: "x"}, {ID: "b", Name: "B", Parent: "a", Role: "local", About: "x"}}} {
		if ValidateCatalog(list) == nil {
			t.Fatal("invalid catalog accepted")
		}
	}
	bare := Default(false)
	v, err := bare.Change([]string{"codex", "vaults"}, true)
	if err != nil || !v.Has("agents.host") || !v.Has("agents") || !v.Has("files") || v.Has("sync") || v.Has("files.host") {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err = v.Change([]string{"agents"}, false); err == nil {
		t.Fatal("orphaned provider")
	}
	if _, err = v.Change([]string{"codex", "agents.host", "agents"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err = v.Change([]string{"unknown"}, true); err == nil {
		t.Fatal("unknown module accepted")
	}
}

func TestUpgradeAndDowngrade(t *testing.T) {
	full := Default(true)
	if err := full.Validate(); err != nil {
		t.Fatal(err)
	}
	if !full.Has("relay") || !full.Has("tailnet") || !full.Has("wireguard") || Default(false).Has("relay") {
		t.Fatal("an upgrade keeps its links, a bare Covey has none")
	}
	if full.Has("monitor") || !full.Has("agents.host") || !full.Has("terminal") {
		t.Fatalf("upgrade choices: %v", full.Enabled)
	}
	// A newer Covey's add-on stays recorded, inactive, through a change made by this version.
	v := Inventory{Version: 1, Revision: 4, Enabled: []string{"future", "share"}}
	next, err := v.Change([]string{"files"}, true)
	if err != nil || !next.Has("future") || !next.Has("share") || !next.Has("files") || next.Revision != 5 {
		t.Fatalf("%+v %v", next, err)
	}
	if (Inventory{Version: 2, Revision: 1, Enabled: []string{}}).Validate() == nil {
		t.Fatal("newer inventory format accepted")
	}
}

func TestTrayExistsOnLinuxOnly(t *testing.T) {
	has := func(goos string) bool {
		for _, d := range CatalogFor(goos) {
			if d.ID == "tray" {
				return true
			}
		}
		return false
	}
	if !has("linux") || has("android") || len(CatalogFor("android")) != len(Catalog)-1 {
		t.Fatal("wrong catalog")
	}
	if Default(false).Has("tray") || !Default(true).Has("tray") {
		t.Fatal("a bare device has no tray, an upgraded one keeps it")
	}
}

func TestRecommendedComesAlongOnce(t *testing.T) {
	v := Default(false)
	if got := v.WithRecommended([]string{"claude"}); !slices.Equal(got, []string{"claude", "mcp"}) {
		t.Fatalf("first time: %v", got)
	}
	v, _ = v.Change([]string{"agents"}, true)
	if v.Has("mcp") {
		t.Fatal("a server's own change brought it along")
	}
	// The owner turned it off: another extra of Agents does not bring it back.
	if got := v.WithRecommended([]string{"claude"}); len(got) != 1 {
		t.Fatalf("again: %v", got)
	}
}
