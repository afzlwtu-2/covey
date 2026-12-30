// Tests for presets: what they may contain, that one part failing leaves the rest, and what a ghost install adds to them.
package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"covey/internal/bootstrap"
)

func TestPresetsAreCheckedBeforeAnythingChanges(t *testing.T) {
	for raw, want := range map[string]string{
		`{}`:                                   "not a Covey preset",
		`{"covey_preset":2}`:                   "newer Covey",
		`{"covey_preset":1,"addons":["nope"]}`: "unknown add-on",
		`{"covey_preset":1,"plugins":[{"id":"../x"}]}`:                    "cannot be a plugin",
		`{"covey_preset":1,"plugins":[{"id":"files"}]}`:                   "cannot be a plugin",
		`{"covey_preset":1,"run":[{"args":["--state","/x","identity"]}]}`: "only run Covey commands",
		`{"covey_preset":1,"run":[{"args":["preset","apply","-"]}]}`:      "only run Covey commands",
	} {
		if _, err := readPreset([]byte(raw)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", raw, err, want)
		}
	}
	for _, name := range []string{"", "../x", ".hidden", "a/b", strings.Repeat("x", 41)} {
		if _, err := presetPath(t.TempDir(), name); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
}

func TestPresetGoesOnAfterAPartThatFails(t *testing.T) {
	s, _, state := openTestDevice(t, "new")
	key := strings.Repeat("ab", 32)
	res := applyPreset(state, s, preset{Version: 1,
		Repos:   []presetRepo{{URL: "ftp://nowhere", Key: key, Name: "Bad"}, {URL: "https://example.com/a", Key: key, Name: "Good"}, {URL: "http://localhost:1", Key: key, Name: "Theirs"}},
		Addons:  []string{"monitor"},
		Plugins: []presetPlugin{{ID: "missing", Key: key}},
	}, "")
	if len(res.Errors) != 2 || !slices.Contains(res.Addons, "monitor") || len(res.Plugins) != 0 {
		t.Fatalf("%+v", res)
	}
	repos, err := packageStore(state).Repos()
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]bool{}
	for _, r := range repos {
		on[r.Name] = r.Enabled
	}
	if good, ok := on["Good"]; !ok || !good {
		t.Error("the repository of the preset is not on")
	}
	if theirs, ok := on["Theirs"]; !ok || theirs {
		t.Error("a repository on the installing computer itself must be listed but off")
	}
}

func TestGhostPresetFollowsThisDevice(t *testing.T) {
	s, _, state := openTestDevice(t, "laptop")
	if _, err := s.ChangeModules([]string{"wireguard", "relay"}, false, false, 0); err != nil {
		t.Fatal(err)
	}
	p, given, err := ghostPreset(state, s, bootstrap.Request{Ghost: true})
	if err != nil || given {
		t.Fatal(given, err)
	}
	for id, want := range map[string]bool{"tailnet": true, "wireguard": false, "relay": false, "terminal": true, "files.host": true, "vaults": false} {
		if slices.Contains(p.Addons, id) != want {
			t.Errorf("%s: %v", id, p.Addons)
		}
	}
	// An owner's choice is kept, plus what the new device needs to be reached.
	if p, given, err = ghostPreset(state, s, bootstrap.Request{Ghost: true, Preset: json.RawMessage(`{"covey_preset":1,"addons":["sync"]}`), RelayJoin: []string{"relay"}}); err != nil || !given || !slices.Equal(p.Addons, []string{"sync", "tailnet", "relay"}) {
		t.Fatalf("%v %v %v", p.Addons, given, err)
	}
	// A server gains services with the devices' add-ons, so it starts with connections only.
	if p, _, err = ghostPreset(state, s, bootstrap.Request{Ghost: true, Server: true}); err != nil || !slices.Equal(p.Addons, []string{"tailnet"}) {
		t.Fatalf("%v %v", p.Addons, err)
	}
}

func TestSavedPresetsArePrivate(t *testing.T) {
	s, _, state := openTestDevice(t, "laptop")
	path, err := presetPath(state, "My server")
	if err != nil {
		t.Fatal(err)
	}
	in, w, _ := os.Pipe()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	_, _ = w.WriteString(`{"covey_preset":1,"plugins":[{"id":"hello","settings":{"password":"x"}}]}`)
	w.Close()
	if err = presetCommand(state, s, []string{"save", "My server", "-"}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
	if err = presetCommand(state, s, []string{"remove", "My server"}); err != nil {
		t.Fatal(err)
	}
}
