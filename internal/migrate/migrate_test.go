package migrate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"covey/internal/storage"
)

func openStore(t *testing.T) *storage.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestUnitTextIsUpgradedOnceAndKeepsTheRest(t *testing.T) {
	old := "[Unit]\nDescription=Covey peer agent\n\n[Service]\nExecStart=/x/covey-core agent --state /s\nRestart=on-failure\nRestartSec=3\n"
	next, changed := UpgradeUnitText(old)
	if !changed || !strings.Contains(next, "\nRestart=always\n") || !strings.Contains(next, "StartLimitIntervalSec=0") || !strings.Contains(next, "ExecStart=/x/covey-core agent --state /s") {
		t.Fatalf("unit:\n%s", next)
	}
	if again, ch := UpgradeUnitText(next); ch || again != next {
		t.Fatal("upgrade is not idempotent")
	}
}

func TestEveryPendingStepRunsOnceWhateverVersionTheDeviceCameFrom(t *testing.T) {
	s := openStore(t)
	ran := []string{}
	mk := func(id string) Step {
		return Step{ID: id, Run: func(context.Context, *Env) error { ran = append(ran, id); return nil }}
	}
	steps := []Step{mk("a"), mk("b"), mk("c")}
	// A device that last ran 0.0.9 had done only "a".
	if err := save(s, Record{Version: "0.0.9", Done: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	rep, err := run(context.Background(), &Env{Store: s, Version: "0.0.14"}, steps)
	if err != nil || rep.Fresh || rep.From != "0.0.9" || rep.To != "0.0.14" {
		t.Fatalf("%+v %v", rep, err)
	}
	if !slices.Equal(ran, []string{"b", "c"}) || !slices.Equal(rep.Ran, ran) {
		t.Fatalf("ran %v", ran)
	}
	rec, _, _ := load(s)
	if rec.Version != "0.0.14" || !slices.Equal(rec.Done, []string{"a", "b", "c"}) || len(rec.History) != 1 {
		t.Fatalf("record %+v", rec)
	}
	// Starting again at the same version does nothing.
	ran = nil
	if rep, err = run(context.Background(), &Env{Store: s, Version: "0.0.14"}, steps); err != nil || len(rep.Ran) != 0 || len(ran) != 0 {
		t.Fatalf("second run %+v %v", rep, err)
	}
	if rec, _, _ = load(s); len(rec.History) != 1 {
		t.Fatalf("history grew without a change: %+v", rec.History)
	}
}

func TestFreshInstallRunsEverythingAndIsRecorded(t *testing.T) {
	s := openStore(t)
	rep, err := Run(context.Background(), &Env{Store: s, Version: "0.0.11", UnitDir: t.TempDir()})
	if err != nil || !rep.Fresh || rep.From != "" || rep.To != "0.0.11" {
		t.Fatalf("%+v %v", rep, err)
	}
	if len(rep.Ran) != len(Steps()) {
		t.Fatalf("ran %v", rep.Ran)
	}
}

func TestAFailingStepIsRetriedAndDoesNotStopTheOthers(t *testing.T) {
	s := openStore(t)
	fail := true
	steps := []Step{
		{ID: "bad", Run: func(context.Context, *Env) error {
			if fail {
				return errors.New("disk full")
			}
			return nil
		}},
		{ID: "good", Run: func(context.Context, *Env) error { return nil }},
	}
	rep, err := run(context.Background(), &Env{Store: s, Version: "1"}, steps)
	if err != nil || rep.Failed["bad"] != "disk full" || !slices.Equal(rep.Ran, []string{"good"}) {
		t.Fatalf("%+v %v", rep, err)
	}
	fail = false
	rep, err = run(context.Background(), &Env{Store: s, Version: "1"}, steps)
	if err != nil || len(rep.Failed) != 0 || !slices.Equal(rep.Ran, []string{"bad"}) {
		t.Fatalf("retry %+v %v", rep, err)
	}
	if rec, _, _ := load(s); rec.Failed != nil {
		t.Fatalf("failure not cleared: %+v", rec)
	}
}

func TestLinuxUnitFileIsRewrittenAndReloaded(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux user units only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "covey-agent.service")
	if err := os.WriteFile(path, []byte("[Unit]\nDescription=x\n[Service]\nRestart=on-failure\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reloads := 0
	env := &Env{Store: openStore(t), Version: "0.0.11", UnitDir: dir, Reload: func(context.Context) error { reloads++; return nil }}
	if _, err := Run(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "Restart=always") || reloads != 1 {
		t.Fatalf("unit %q reloads=%d", got, reloads)
	}
}

func TestAgentsTabStateIsRemoved(t *testing.T) {
	s := openStore(t)
	state := t.TempDir()
	for _, dir := range []string{"agents/tools/node_modules", "agents/sessions", "t3", "notify/inbox", "ssh"} {
		if err := os.MkdirAll(filepath.Join(state, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"agents-v1", "t3-v1", "notify-v1", "kept-v1"} {
		if err := s.SetPreference(key, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeAgentsTabState(context.Background(), &Env{Store: s, State: state}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"agents", "t3", "notify"} {
		if _, err := os.Stat(filepath.Join(state, dir)); !os.IsNotExist(err) {
			t.Fatalf("%s survived: %v", dir, err)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "ssh")); err != nil {
		t.Fatal("unrelated state was removed")
	}
	for key, want := range map[string]bool{"agents-v1": false, "t3-v1": false, "notify-v1": false, "kept-v1": true} {
		if _, ok, _ := s.Preference(key); ok != want {
			t.Fatalf("preference %s present=%v", key, ok)
		}
	}
	// Idempotent: a second run on clean state succeeds.
	if err := removeAgentsTabState(context.Background(), &Env{Store: s, State: state}); err != nil {
		t.Fatal(err)
	}
}

func TestPendingListsWhatRunWouldDoAndNothingAfter(t *testing.T) {
	s := openStore(t)
	steps := []Step{
		{ID: "a", Since: "1", Info: "first", Run: func(context.Context, *Env) error { return nil }},
		{ID: "b", Since: "2", Info: "second", Run: func(context.Context, *Env) error { return errors.New("busy") }},
	}
	got, fresh, err := pending(s, steps)
	if err != nil || !fresh || len(got) != 2 || got[0].ID != "a" || got[1].Info != "second" || got[0].Failed != "" {
		t.Fatalf("before: %+v %v %v", got, fresh, err)
	}
	if _, err := run(context.Background(), &Env{Store: s, Version: "2"}, steps); err != nil {
		t.Fatal(err)
	}
	got, fresh, err = pending(s, steps)
	if err != nil || fresh || len(got) != 1 || got[0].ID != "b" || got[0].Failed != "busy" {
		t.Fatalf("after: %+v %v %v", got, fresh, err)
	}
}
