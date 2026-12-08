// Package migrate carries a device's Covey state forward across releases.
//
// The SQLite schema migrates by itself when the store opens (storage.Open, PRAGMA user_version,
// one step at a time from any older version). This package covers everything else a release
// may need to change on an existing install: service units, preferences, files on disk.
//
// Every step has a stable ID and is idempotent. What has run is recorded by ID, not by version
// number, so a device that jumps from 0.0.9 to 0.0.14 runs every step it has not run yet, in
// order, and a device that is already current runs none. A fresh install runs the same steps
// against empty state, which they must tolerate, and ends up recorded as current. A failing step
// is recorded and retried on the next start; later steps still run.
package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"covey/internal/storage"
)

const recordKey = "app-migrations-v1"

// Env is what a step may touch.
type Env struct {
	Store *storage.Store
	// State is the private state directory.
	State string
	// Version is the version of the program running now.
	Version string
	// UnitDir overrides ~/.config/systemd/user (tests).
	UnitDir string
	// Reload runs `systemctl --user daemon-reload`; nil skips it (tests, non-Linux).
	Reload func(context.Context) error
	// OpenFirewall opens the agent port in the Linux firewall without prompting; nil skips it
	// (tests, non-Linux). It reports whether the port is now open.
	OpenFirewall func(context.Context) (bool, error)
	Now          func() time.Time
}

// Step is one migration.
type Step struct {
	ID    string
	Since string // the release that introduced it, for the report
	Info  string
	Run   func(context.Context, *Env) error
}

// Record is what is stored: the version last run, every step done, and a short history.
type Record struct {
	Version string            `json:"version"`
	Done    []string          `json:"done"`
	Failed  map[string]string `json:"failed,omitempty"`
	History []HistoryEntry    `json:"history,omitempty"`
}

type HistoryEntry struct {
	From string   `json:"from"`
	To   string   `json:"to"`
	At   string   `json:"at"`
	Ran  []string `json:"ran,omitempty"`
}

// Report says what a call did.
type Report struct {
	From   string            `json:"from"`
	To     string            `json:"to"`
	Fresh  bool              `json:"fresh"`
	Ran    []string          `json:"ran,omitempty"`
	Failed map[string]string `json:"failed,omitempty"`
}

// Steps is the ordered registry. Append new steps; never reorder or reuse an ID.
func Steps() []Step {
	return []Step{
		{
			ID:    "linux-agent-unit-restart-always",
			Since: "0.0.11",
			Info:  "the Linux agent service restarts after any exit, so the daemon keeps serving with no app open",
			Run:   upgradeAgentUnit,
		},
		{
			ID:    "linux-firewall-open-agent-port",
			Since: "0.0.12",
			Info:  "the agent port is opened for every address, not only the subnet seen at install time",
			Run:   openAgentPort,
		},
		{
			ID:    "remove-agents-tab-state",
			Since: "0.1.5",
			Info:  "the Agents tab was removed: its installed agent tools, conversations, T3 Code gateway and alert state are deleted",
			Run:   removeAgentsTabState,
		},
	}
}

// removedAgentsDirs and removedAgentsPreferences are what the removed Agents tab kept: its own
// npm prefix of agent tools (often hundreds of MB), session journals, the T3 Code gateway
// token and the alert inbox.
var (
	removedAgentsDirs        = []string{"agents", "t3", "notify"}
	removedAgentsPreferences = []string{"agents-v1", "t3-v1", "notify-v1"}
)

func removeAgentsTabState(ctx context.Context, env *Env) error {
	var errs []error
	if env.State != "" {
		for _, dir := range removedAgentsDirs {
			if err := os.RemoveAll(filepath.Join(env.State, dir)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for _, key := range removedAgentsPreferences {
		if _, err := env.Store.DB.ExecContext(ctx, "DELETE FROM preferences WHERE key=?", key); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func load(s *storage.Store) (Record, bool, error) {
	var rec Record
	raw, ok, err := s.Preference(recordKey)
	if err != nil || !ok {
		return rec, false, err
	}
	if err = json.Unmarshal([]byte(raw), &rec); err != nil {
		// A damaged record is treated as unknown history: every step is idempotent.
		return Record{}, true, nil
	}
	return rec, true, nil
}

func save(s *storage.Store, rec Record) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.SetPreference(recordKey, string(b))
}

// Run applies every step not yet done, then records the running version. It is safe to call
// on every start, from the daemon and from the app at once.
// PendingStep is a step this device has not completed: never run, or failed last time.
type PendingStep struct {
	ID     string `json:"id"`
	Since  string `json:"since"`
	Info   string `json:"info"`
	Failed string `json:"failed,omitempty"`
}

// Pending lists, in order, the steps Run would run now, without running them, and whether
// nothing was ever recorded (a fresh install, where they run against empty state). The app uses
// it to show an update in the foreground before it opens.
func Pending(s *storage.Store) ([]PendingStep, bool, error) {
	return pending(s, Steps())
}

func pending(s *storage.Store, steps []Step) ([]PendingStep, bool, error) {
	if s == nil {
		return nil, false, errors.New("migrate: no store")
	}
	rec, existed, err := load(s)
	if err != nil {
		return nil, false, err
	}
	out := []PendingStep{}
	for _, st := range steps {
		if slices.Contains(rec.Done, st.ID) {
			continue
		}
		out = append(out, PendingStep{ID: st.ID, Since: st.Since, Info: st.Info, Failed: rec.Failed[st.ID]})
	}
	return out, !existed, nil
}

func Run(ctx context.Context, env *Env) (Report, error) {
	return run(ctx, env, Steps())
}

func run(ctx context.Context, env *Env, steps []Step) (Report, error) {
	if env == nil || env.Store == nil {
		return Report{}, errors.New("migrate: no store")
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	rec, existed, err := load(env.Store)
	if err != nil {
		return Report{}, err
	}
	rep := Report{From: rec.Version, To: env.Version, Fresh: !existed}
	for _, st := range steps {
		if slices.Contains(rec.Done, st.ID) {
			continue
		}
		if err = st.Run(ctx, env); err != nil {
			if rec.Failed == nil {
				rec.Failed = map[string]string{}
			}
			rec.Failed[st.ID] = err.Error()
			if rep.Failed == nil {
				rep.Failed = map[string]string{}
			}
			rep.Failed[st.ID] = err.Error()
			continue
		}
		delete(rec.Failed, st.ID)
		rec.Done = append(rec.Done, st.ID)
		rep.Ran = append(rep.Ran, st.ID)
	}
	if len(rec.Failed) == 0 {
		rec.Failed = nil
	}
	if rec.Version != env.Version || len(rep.Ran) > 0 {
		rec.History = append(rec.History, HistoryEntry{From: rec.Version, To: env.Version, At: env.Now().UTC().Format(time.RFC3339), Ran: rep.Ran})
		if len(rec.History) > 20 {
			rec.History = rec.History[len(rec.History)-20:]
		}
	}
	rec.Version = env.Version
	if err = save(env.Store, rec); err != nil {
		return rep, err
	}
	return rep, nil
}

// unitPath is the user service the installers write.
func unitPath(env *Env) string {
	dir := env.UnitDir
	if dir == "" {
		cfg := os.Getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			home, _ := os.UserHomeDir()
			cfg = filepath.Join(home, ".config")
		}
		dir = filepath.Join(cfg, "systemd", "user")
	}
	return filepath.Join(dir, "covey-agent.service")
}

// UpgradeUnitText turns an older agent unit into the current one. The second result says
// whether anything changed.
func UpgradeUnitText(text string) (string, bool) {
	out := text
	out = strings.ReplaceAll(out, "\nRestart=on-failure\n", "\nRestart=always\n")
	if strings.Contains(out, "\nRestart=always\n") && !strings.Contains(out, "\nStartLimitIntervalSec=") {
		// Restart=always with the default start limit would give up after a crash loop; the
		// daemon is the part that must stay up.
		out = strings.Replace(out, "[Unit]\n", "[Unit]\nStartLimitIntervalSec=0\n", 1)
	}
	return out, out != text
}

func upgradeAgentUnit(ctx context.Context, env *Env) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	path := unitPath(env)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil // no service on this machine: nothing to carry forward
	}
	if err != nil {
		return err
	}
	next, changed := UpgradeUnitText(string(data))
	if !changed {
		return nil
	}
	staged := path + ".new"
	if err = os.WriteFile(staged, []byte(next), 0o644); err != nil {
		return err
	}
	if err = os.Rename(staged, path); err != nil {
		return err
	}
	if env.Reload != nil {
		if err = env.Reload(ctx); err != nil {
			return fmt.Errorf("unit updated; daemon-reload failed: %w", err)
		}
	}
	return nil
}

// openAgentPort opens the agent port when that can be done without asking anyone (root, or
// passwordless sudo). Otherwise it leaves the app to offer the one-tap prompt; it is not a failure.
func openAgentPort(ctx context.Context, env *Env) error {
	if env.OpenFirewall == nil {
		return nil
	}
	opened, err := env.OpenFirewall(ctx)
	if err != nil {
		return err
	}
	if opened && env.Store != nil {
		return env.Store.SetPreference("firewall-opened-v1", "true")
	}
	return nil
}
