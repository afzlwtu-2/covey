// Checks that turning services on or off starts and stops their workers once, waits for running work, and that every gated command names a real add-on.
package main

import (
	"context"
	"covey/internal/devmode"
	"covey/internal/features"
	"covey/internal/storage"
	"iter"
	"maps"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func moduleStore(t *testing.T) (*storage.Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "device")
	s, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out: " + what)
}

func TestSupervisedServiceFollowsChoicesFromAnotherProcess(t *testing.T) {
	s, dir := moduleStore(t)
	other, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err = s.BootstrapModules(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchModuleChanges(ctx, dir, s)
	var running, starts atomic.Int32
	var busy atomic.Bool
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		superviseModule(ctx, s, func() bool { return s.ModuleEnabled("agents") }, busy.Load, func(ctx context.Context) <-chan struct{} {
			done := make(chan struct{})
			starts.Add(1)
			if running.Add(1) != 1 {
				t.Error("two instances at once")
			}
			go func() {
				defer close(done)
				<-ctx.Done()
				time.Sleep(20 * time.Millisecond)
				running.Add(-1)
			}()
			return done
		})
	}()
	time.Sleep(50 * time.Millisecond)
	if starts.Load() != 0 {
		t.Fatal("started while off")
	}
	set := func(id string, on bool) {
		t.Helper()
		if _, err := other.ChangeModules([]string{id}, on, false, 0); err != nil {
			t.Fatal(err)
		}
		touchAgentWake(dir, agentWakeModules)
	}
	set("agents", true)
	eventually(t, "start", func() bool { return running.Load() == 1 })
	set("share", true)
	time.Sleep(50 * time.Millisecond)
	if starts.Load() != 1 {
		t.Fatal("an unrelated change restarted the service")
	}
	busy.Store(true)
	set("agents", false)
	time.Sleep(100 * time.Millisecond)
	if running.Load() != 1 {
		t.Fatal("stopped during its work")
	}
	busy.Store(false)
	eventually(t, "stop after work", func() bool { return running.Load() == 0 })
	set("agents", true)
	eventually(t, "restart", func() bool { return running.Load() == 1 && starts.Load() == 2 })
	cancel()
	<-ended
	if running.Load() != 0 {
		t.Fatal("left running")
	}
}

// The app asks what an update has to change before a new install has its identity.
func TestMigrationsAreListedBeforeTheFirstIdentity(t *testing.T) {
	s, dir := moduleStore(t)
	if err := migrateCommand(dir, s, []string{"--pending"}); err != nil {
		t.Fatal(err)
	}
	if err := migrateCommand(dir, s, []string{"--what"}); err == nil {
		t.Fatal("accepted an unknown option")
	}
}

// Developer mode lets others read this device's logs and tap in the app; without its add-on
// there would be no switch left for it.
func TestDeveloperModeEndsWithItsAddOn(t *testing.T) {
	s, dir := moduleStore(t)
	if err := s.BootstrapModules(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeModules([]string{"developer"}, true, false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := devmode.Set(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := moduleCommand(dir, s, []string{"list"}); err != nil || !devmode.Enabled(dir) {
		t.Fatal("reading the list changed developer mode", err)
	}
	if err := moduleCommand(dir, s, []string{"disable", "developer"}); err != nil || devmode.Enabled(dir) {
		t.Fatal("developer mode outlived its add-on", err)
	}
}

func TestEveryGatedCommandNamesAnAddOn(t *testing.T) {
	seen := registeredCommands()
	for op := range programCommands {
		if !seen[op] {
			t.Errorf("%s belongs to an add-on's program but is no command", op)
		}
	}
	for op := range seen {
		if programCommands[op] == "" && op != "action-revoke" { // taking access back works everywhere
			t.Errorf("the bare Covey does not know which program has %s", op)
		}
	}
	for op := range moduleCommands {
		if !seen[op] {
			t.Errorf("%s is gated but is no command", op)
		}
		if _, ok := features.Find(moduleCommands[op]); !ok {
			t.Errorf("%s names an unknown add-on %s", op, moduleCommands[op])
		}
	}
	// Connectivity, trust and recovery must work on a device with no add-ons.
	for _, op := range []string{"init", "identity", "pair", "finish", "peers", "approve", "revoke", "remove", "invite",
		"resolve", "relay", "tailnet", "wireguard", "networks", "discover", "network-policy", "speedtest", "modules", "packages",
		"update-offer", "update-pull", "prepare-link", "theme", "doctor", "migrate", "share-text-access", "access", "sync-owner-stop"} {
		if moduleCommands[op] != "" {
			t.Errorf("%s must not need an add-on", op)
		}
	}
	if !slices.Contains([]string{"files"}, moduleCommands["media-serve"]) {
		t.Error("vaults and local previews need the loopback media server without Media streaming")
	}
}

// registeredCommands are the commands of the add-ons in this build.
func registeredCommands() map[string]bool {
	seen := map[string]bool{}
	for _, names := range []iter.Seq[string]{maps.Keys(earlyCommands), maps.Keys(storeCommands), maps.Keys(peerCommands), maps.Keys(remoteCommands)} {
		for op := range names {
			seen[op] = true
		}
	}
	return seen
}
